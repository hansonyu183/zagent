"""One DM endpoint per employee. Only the selected worker receives tools."""

import asyncio
import json
import logging
from pathlib import Path
from threading import Lock
from secrets import compare_digest
from fastapi import HTTPException, Request
from fastapi.responses import StreamingResponse
from qwenpaw.hub.agent_channels import account
from qwenpaw.hub.resources import project
from qwenpaw.hub.plugin_admin import PluginAdmin
from qwenpaw.utils.io_utils import write_json_atomic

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
    def __init__(
        self, path, config, models, control, directory, credentials, require_channel
    ):
        self.path = path
        self.config = config
        self.owner = config["owner"]
        self.uid = config["user"]
        self.agent = config["agent"]
        self.models = models
        self.control = control
        self.directory = directory
        self.credentials = credentials
        self.require_channel = require_channel

    def check(self):
        if json.loads(self.path.read_bytes()) != self.config:
            raise PermissionError
        self.require_channel()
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

    async def respond(self, exchange, text, trace):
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
        print("Employee dispatch", trace, key, flush=True)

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
                print("Employee accepted", trace, flush=True)
                return result
            return "验收未通过，未自动重试。请核实执行状态。"

        if key == "oit":
            policy = Personal(
                self.owner, self.uid, worker, self.control, self.directory, self.check
            )
            return await policy.respond(model, text, review)
        result = await model(task, (self.uid, worker, None, None), self.cloud)
        return await review(result)


def mapping_admin(files, users, accounts):
    lock = Lock()

    def credentials(actor, uid, data):
        username = users().get(uid)
        if not username:
            raise HTTPException(400, "需要启用的 Hub 用户")
        with lock:
            path = next((p for p, row in files.items() if row["user"] == uid), None)
            if not path:
                raise HTTPException(400, "请先配置员工交流 Agent 和专属机器人")
            row = files[path]
            roster = accounts()
            if data is not None:
                owner = data.get("owner")
                if not isinstance(owner, str) or owner not in roster:
                    raise HTTPException(400, "请选择启用的员工账号")
                if data.get("previous") != row["owner"] or any(
                    json.loads(p.read_bytes()) != config for p, config in files.items()
                ):
                    raise HTTPException(409, "映射已变化，请重新加载")
                if any(c["owner"] == owner and c["user"] != uid for c in files.values()):
                    raise HTTPException(409, "员工账号已绑定其他用户")
                if owner != row["owner"]:
                    updated = dict(row, owner=owner)
                    write_json_atomic(path, updated)
                    files[path] = updated
                    logging.getLogger(__name__).info(
                        "Mattermost owner changed actor=%s user=%s", actor, uid
                    )
                    row = updated
            return dict(username=username, owner=row["owner"], accounts=roster)

    return PluginAdmin(
        "mattermost", Path(__file__).with_name("admin.html").read_text("utf-8"),
        None, credentials,
    )


def attach(hub, control, site, directory, private, *, accounts=None):
    from chat_channel import Channel
    from nextcloud.main import plugin as cloud
    from oit.main import plugin as oit

    service = hub.state.runtime_service
    root = service.root_dir / "oit-chat"
    files = {p: json.loads(p.read_bytes()) for p in (root / "employees").glob("*.json")}
    validate(list(files.values()))
    if accounts:
        admins = hub.state.plugin_admins
        admins.register(mapping_admin(files, admins.users, accounts))
    original = service.credential_provider
    credentials = {}

    def provision(record):
        values = original(record)
        if record.owner_user_id in users:
            credentials[record.owner_user_id] = record, values
        return values

    users = {c["user"] for c in files.values()}
    service.credential_provider = provision

    def authorize(c, bearer):
        record, _ = credentials[c["user"]]
        fields = account(
            record, native_agent_id(record.runtime_id, c["agent"]), "mattermost"
        )
        token = fields.get("bot_token")
        if not (
            token
            and fields.get("enabled")
            and not fields.get("dm_disabled")
            and not fields.get("access_control_dm")
            and fields.get("dm_policy") != "allowlist"
            and fields.get("url") == site
            and compare_digest(bearer, ("Bearer " + token).encode())
        ):
            return None
        with hub.state.model_gateway.catalog.store.connect() as db:
            if "channel/mattermost" not in project(db, c["agent"], versions=True):
                raise HTTPException(403)
        return token

    async def run(path, c, bearer, token):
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

        def require_channel():
            if not authorize(c, bearer):
                raise PermissionError

        policy = Employee(
            path,
            c,
            models,
            control,
            directory,
            credentials,
            require_channel,
        )
        state = root / c["bot"]
        state.mkdir(mode=0o700, exist_ok=True)
        async with Channel(
            site, token, c["bot"], state, models[c["agent"]], personal=policy
        ) as channel:
            print("Employee channel connected", flush=True)
            while files[path] is c:
                yield "connected\n" if channel.ready.is_set() else "disconnected\n"
                await asyncio.sleep(5)

    @private.post("/mattermost/connect")
    async def connect(request: Request, data: dict):
        if data.get("url") != site:
            raise HTTPException(403)
        bearer = request.headers.get("authorization", "").encode()
        for path, c in files.items():
            if c["user"] not in credentials:
                continue
            token = authorize(c, bearer)
            if not token:
                continue
            return StreamingResponse(
                run(path, c, bearer, token), media_type="text/plain"
            )
        raise HTTPException(403)
