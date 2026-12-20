"""Disposable Hub, native local sandbox, synthetic OpenAI stream."""

import json
import os
import re
import threading
import time
import uuid
from contextlib import contextmanager
from pathlib import Path

import httpx
import uvicorn
from fastapi.testclient import TestClient
from qwenpaw.hub.control_app import create_hub_app

from admin_api import publish
from oit_hub import install


class Model:
    def __init__(self):
        self.requests = {}
        self.replies = {}

    def __call__(self, request):
        body = json.loads(request.content)
        msg = body["messages"][-1]
        tool = msg["role"] == "user"
        if tool:
            call_id = re.search(r"call_[0-9a-f]{24}", str(msg["content"]))[0]
            name, args = self.requests.pop(call_id)
            self.tools = {t["function"]["name"] for t in body["tools"]}
            delta = {
                "role": "assistant",
                "tool_calls": [
                    dict(
                        index=0,
                        id=call_id,
                        type="function",
                        function=dict(name=name, arguments=json.dumps(args)),
                    )
                ],
            }
        else:
            self.replies[msg["tool_call_id"]] = msg["content"]
            delta = {"role": "assistant", "content": "ok"}
        chunk = dict(
            id="chatcmpl-probe", object="chat.completion.chunk", created=1, model=body["model"]
        )
        parts = [
            dict(chunk, choices=[dict(index=0, delta=delta, finish_reason=None)]),
            dict(
                chunk,
                choices=[dict(index=0, delta={}, finish_reason="tool_calls" if tool else "stop")],
            ),
            dict(
                chunk,
                choices=[],
                usage=dict(prompt_tokens=10, completion_tokens=3, total_tokens=13),
            ),
        ]
        return httpx.Response(
            200,
            headers={"content-type": "text/event-stream"},
            content="".join("data: " + json.dumps(p) + "\n\n" for p in parts) + "data: [DONE]\n\n",
        )


class Member:
    def __init__(self, client, name, admin=None):
        self.client = client
        credentials = dict(username=name, password=uuid.uuid4().hex)
        if admin:
            admin.call("hub/admin/users", credentials)
        login = self.call("auth/login" if admin else "auth/register", credentials)
        self.headers = {"Authorization": "Bearer " + login["token"]}
        self.uid = login["user"]["user_id"]

    def call(self, path, body=None, method=None):
        r = self.client.request(
            method or ("GET" if body is None else "POST"),
            "/api/" + path,
            headers=getattr(self, "headers", {}),
            json=body,
        )
        r.raise_for_status()
        return r.json() if r.content else None

    def chat(self, model, name, args, claim, agent="default", *, session=None):
        self.headers["X-Agent-Id"] = agent
        call_id = "call_" + uuid.uuid4().hex[:24]
        model.requests[call_id] = name, args
        path = "console/chat/task"
        task = self.call(
            path,
            dict(
                channel="console",
                user_id=claim,
                session_id=session or "console:" + uuid.uuid4().hex,
                input=[
                    dict(role="user", type="message", content=[dict(type="text", text=call_id)])
                ],
                request_context={"approval_level": "off"},
            ),
        )
        for _ in range(160):
            time.sleep(0.2)
            if self.call(path + "/" + task["task_id"])["status"] == "finished":
                return model.replies.pop(call_id)
        raise TimeoutError("tool")


@contextmanager
def native(root, package, contracts, transport=None, *, extension=None):
    model = Model()
    hub = create_hub_app(root_dir=root / "hub", model_transport=httpx.MockTransport(model))
    sock = root / "oit.sock"
    app = install(hub, sock, contracts, transport)
    plugins = ["oit"]
    if extension:
        app, plugin_id = extension(app, hub, sock)
        plugins.append(plugin_id)
    service = hub.state.runtime_service
    listener = uvicorn.Server(
        uvicorn.Config(app, uds=str(sock), lifespan="off", log_level="warning")
    )
    thread = threading.Thread(target=listener.run)
    with TestClient(app, client=("127.0.0.1", 1234)) as client:
        marker = Path(os.environ["PLUGIN_LAB"]) / ".runtimes"
        marker.touch(exist_ok=False)
        thread.start()
        try:
            admin = Member(client, "owner")
            publish(root / "hub")
            a, b = Member(client, "alice", admin), Member(client, "bob", admin)
            conn = admin.call(
                "hub/admin/model-connections",
                dict(
                    name="lab",
                    quota_scope="lab",
                    base_url="http://lab.invalid/v1",
                    api_key=uuid.uuid4().hex,
                ),
            )
            mid = admin.call(
                "hub/admin/models",
                dict(
                    name="Flash",
                    connection_id=conn["id"],
                    upstream_model="Flash",
                    all_members=True,
                    input_token_limit=64000,
                    output_token_limit=1024,
                    budget_verified=True,
                    supports_tool_calling=True,
                ),
            )["id"]
            policy = admin.call("hub/admin/model-policy")
            admin.call(
                "hub/admin/model-policy",
                dict(revision=policy["revision"], default_model_id=mid),
                "PUT",
            )
            for user, key in [(a, "lab-a"), (b, "lab-b")]:
                user.call("hub/runtimes", {"runtime_id": key})
                record = service.get(key)
                hub.state.auth_service.credential_vault.put(
                    tenant_id=record.tenant_id,
                    scope="tenant",
                    name="NO_PROXY",
                    value="127.0.0.1,localhost",
                )
                work = record.working_dir
                for plugin in plugins:
                    p = work / "plugins" / plugin
                    p.mkdir(parents=True)
                    for file in ("main.py", "plugin.json"):
                        (p / file).write_bytes((package / plugin / file).read_bytes())
                (work / "config.json").write_text(
                    json.dumps(
                        dict(
                            agents=dict(profiles={}, create_qa_agent=False),
                            plugins={name: {"enabled": True} for name in plugins},
                        )
                    )
                )
                rec = admin.call("hub/runtimes/" + key + "/start", {})
                print("start", rec["pid"], rec["security_level"], flush=True)
                assert rec["security_level"].startswith("isolated-local")
                if user == a:
                    user.call("agents", dict(id="second", name="Second"))
                for agent in ["default", "second"] if user == a else ["default"]:
                    user.headers["X-Agent-Id"] = agent
                    slot = dict(provider_id="hub-managed", model=mid)
                    user.call("models/active", dict(**slot, scope="agent", agent_id=agent), "PUT")
                    assert user.call("models/active")["active_llm"] == slot
                    for _ in range(80):
                        if {"oit_apis", "oit_call"} <= {
                            x["name"] for x in user.call("tools") if x["enabled"]
                        }:
                            break
                        time.sleep(0.2)
                    else:
                        raise TimeoutError("OIT tool registration")
            yield admin, a, b, model
        finally:
            try:
                for record in service.list():
                    if record.pid:
                        print("stop", record.pid, service.stop(record.runtime_id).state, flush=True)
                marker.unlink()
            finally:
                listener.should_exit = True
                thread.join()
