"""One DM endpoint per employee. Only the selected worker receives tools."""

import asyncio
import json
from contextlib import asynccontextmanager

import httpx
from qwenpaw.hub.personal_access import native_agent_id

from assistant_model import HubModel
from personal import Personal


def validate(configs):
    for key in ("user", "owner", "bot"):
        if len({c[key] for c in configs}) != len(configs):
            raise ValueError("重复的员工或机器人绑定")
    for c in configs:
        workers = c["workers"]
        if (
            len(set(workers.values())) != len(workers)
            or not workers
            or c["agent"] in workers.values()
            or not all(workers.values())
        ):
            raise ValueError("交流 Agent 与执行 Agent 必须分离")


class Employee:
    def __init__(self, path, config, models, control, directory, credentials):
        self.path = path
        self.config = config
        self.owner = config["owner"]
        self.uid = config["user"]
        self.agent = config["agent"]
        self.models = models
        self.control = control
        self.directory = directory
        self.credentials = credentials

    def check(self):
        if json.loads(self.path.read_bytes()) != self.config:
            raise PermissionError
        self.models[self.agent].authorize(self.uid, self.agent)
        return self.config

    def cloud(self, name, args):
        self.check()
        if "local" in args or "content" in args:
            raise ValueError("工作区传输需在员工工作区发起")
        record, values = self.credentials[self.uid]
        with httpx.Client(
            transport=httpx.HTTPTransport(uds=values["NC_SOCKET"]),
            trust_env=False,
            timeout=90,
        ) as client:
            return (
                client.post(
                    "http://localhost/nextcloud/tool",
                    headers={"Authorization": "Bearer " + values["NC_TOKEN"]},
                    json=dict(
                        runtime=record.runtime_id,
                        tenant=record.tenant_id,
                        action=name.removeprefix("nextcloud_"),
                        args=args,
                    ),
                )
                .raise_for_status()
                .json()
            )

    async def respond(self, exchange, text):
        self.check()
        workers = self.config["workers"]
        parts = text.split(maxsplit=1)
        key = parts[0]
        task = parts[1] if len(parts) > 1 else ""
        if key in ("oit", "nextcloud") and key not in workers:
            return "未配置对应的执行助手。"
        if key not in workers:
            key, task = "通用", text
        if key not in workers or not task.strip():
            return "请指定任务，支持的入口为 " + "、".join(workers)
        worker = workers[key]
        model = self.models[worker]

        async def review(result):
            self.check()
            if not isinstance(result, str) or not result.strip():
                return "未取得执行结果，请核实后再操作。"
            verdict = await exchange(
                json.dumps(dict(request=text, result=result), ensure_ascii=False),
                (self.uid, self.agent, None, None),
                None,
            )
            self.check()
            model.authorize(self.uid, worker)
            if verdict.strip() == "PASS":
                return result
            return "验收未通过，未自动重试。请核实执行状态。"

        if key == "oit":
            policy = Personal(
                self.owner, self.uid, worker, self.control, self.directory, self.check
            )
            return await policy.respond(model, text, review)
        result = await model(task, (self.uid, worker, None, None), self.cloud)
        return await review(result)


def attach(hub, control, site, directory):
    from chat_channel import Channel
    from nextcloud.main import plugin as cloud
    from oit.main import plugin as oit

    service = hub.state.runtime_service
    root = service.root_dir / "oit-chat"
    files = {p: json.loads(p.read_bytes()) for p in (root / "employees").glob("*.json")}
    validate(list(files.values()))
    original = service.credential_provider
    credentials = {}

    def provision(record):
        values = original(record)
        if record.owner_user_id in users:
            credentials[record.owner_user_id] = record, values
        return values

    users = {c["user"] for c in files.values()}
    service.credential_provider = provision

    async def run(path, c):
        uid = c["user"]

        def capability(agent):
            record, values = credentials[uid]
            return (
                values["QWENPAW_HUB_MODEL_TOKEN"]
                + ":"
                + native_agent_id(record.runtime_id, agent)
            )

        models = {
            agent: HubModel(
                hub.state.model_gateway,
                lambda a=agent: capability(a),
                c["model"],
                {"oit": oit, "nextcloud": cloud}.get(key),
            )
            for key, agent in [("", c["agent"]), *c["workers"].items()]
        }
        policy = Employee(path, c, models, control, directory, credentials)
        state = root / c["bot"]
        state.mkdir(mode=0o700, exist_ok=True)
        while True:
            try:
                async with Channel(
                    site,
                    c["token"],
                    c["bot"],
                    state,
                    models[c["agent"]],
                    personal=policy,
                ):
                    print("Employee channel connected", flush=True)
                    await asyncio.Future()
            except Exception as error:
                print("Employee channel unavailable", type(error).__name__, flush=True)
                await asyncio.sleep(30)

    lifespan = hub.router.lifespan_context

    @asynccontextmanager
    async def connected(app):
        async with lifespan(app) as value:
            tasks = [asyncio.create_task(run(p, c)) for p, c in files.items()]
            try:
                yield value
            finally:
                for task in tasks:
                    task.cancel()
                await asyncio.gather(*tasks, return_exceptions=True)

    hub.router.lifespan_context = connected
