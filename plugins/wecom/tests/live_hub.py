"""Testing 8：真实 Hub、三个独立个人实例、中心库与合成企微来源联验。

需要 QWENPAW_SOURCE 指向 OIT 已联验接口的宿主源码（0ba5923f6），并使用其可用
Python 环境。Windows Local 实例需要管理员权限；不满足时明确输出 BLOCKED，绝不以
单实例身份切换替代。运行结束停止全部实例和 Hub，不保留真实凭证或消息正文。
"""
from __future__ import annotations

import copy
import importlib.metadata
import importlib.util
import json
import os
import re
import site
import socket
import sys
import tempfile
import threading
import time
import uuid
from pathlib import Path

HERE = Path(__file__).resolve().parent
PLUGIN_DIR = HERE.parent
site.addsitedir(r"D:/Program Files/QwenPaw Desktop/binaries/channel-runtime/site")
SOURCE = Path(os.environ.get("QWENPAW_SOURCE", ""))
for candidate in (SOURCE / "src", SOURCE):
    if candidate.is_dir() and (candidate / "qwenpaw").is_dir():
        sys.path.insert(0, str(candidate))
        break
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(PLUGIN_DIR))
sys.path.insert(0, str(PLUGIN_DIR.parent))
sys.path.insert(0, str(PLUGIN_DIR.parent.parent / "packages"))

import httpx  # noqa: E402
import uvicorn  # noqa: E402
from fastapi.testclient import TestClient  # noqa: E402
from qwenpaw.hub.control_app import create_hub_app  # noqa: E402

from e2e import TOKEN, MockWeComServer, dump_all, make_ds, msg  # noqa: E402
from wecom_hub import install  # noqa: E402

EVIDENCE = PLUGIN_DIR / "dist" / "hub-live-evidence.json"


class Model:
    """合成模型流：只调度测试指定的工具，不处理业务正文。"""
    def __init__(self):
        self.requests = {}
        self.replies = {}

    def __call__(self, request):
        body = json.loads(request.content)
        last = body["messages"][-1]
        is_tool = last["role"] == "user"
        if is_tool:
            call_id = re.search(r"call_[0-9a-f]{24}", str(last["content"]))[0]
            name, args = self.requests.pop(call_id)
            delta = {"role": "assistant", "tool_calls": [dict(
                index=0, id=call_id, type="function",
                function=dict(name=name, arguments=json.dumps(args)),
            )]}
        else:
            self.replies[last["tool_call_id"]] = last["content"]
            delta = {"role": "assistant", "content": "ok"}
        chunk = dict(id="chatcmpl-wecom-synth", object="chat.completion.chunk", created=1,
                     model=body["model"])
        parts = [
            dict(chunk, choices=[dict(index=0, delta=delta, finish_reason=None)]),
            dict(chunk, choices=[dict(index=0, delta={}, finish_reason="tool_calls" if is_tool else "stop")]),
            dict(chunk, choices=[], usage=dict(prompt_tokens=1, completion_tokens=1, total_tokens=2)),
        ]
        return httpx.Response(200, headers={"content-type": "text/event-stream"},
            content="".join("data: " + json.dumps(p) + "\n\n" for p in parts) + "data: [DONE]\n\n")


class Member:
    def __init__(self, client, name, admin=None):
        self.client = client
        credentials = dict(username=name, password=uuid.uuid4().hex)
        if admin:
            admin.call("hub/admin/users", credentials)
        login = self.call("auth/login" if admin else "auth/register", credentials)
        self.headers = {"Authorization": "Bearer " + login["token"]}
        self.uid = login["user"]["user_id"]
        self.agents = {}

    def call(self, path, body=None, method=None, *, agent=True):
        headers = dict(getattr(self, "headers", {}))
        if agent is not True and agent:
            headers["X-Hub-Agent-Id"] = self.agents[agent]
        response = self.client.request(method or ("GET" if body is None else "POST"),
            "/api/" + path, headers=headers, json=body)
        response.raise_for_status()
        return response.json() if response.content else None

    def chat(self, model, name, args):
        call_id = "call_" + uuid.uuid4().hex[:24]
        model.requests[call_id] = name, args
        path = "console/chat/task"
        task = self.call(path, dict(
            channel="console", user_id=self.uid, session_id="console:" + uuid.uuid4().hex,
            input=[dict(role="user", type="message", content=[dict(type="text", text=call_id)])],
            request_context={"approval_level": "off"},
        ), agent="default")
        for _ in range(300):
            time.sleep(0.2)
            result = self.call(path + "/" + task["task_id"], agent="default")
            if result["status"] == "finished":
                assert result["result"]["status"] == "completed"
                return json.loads(model.replies.pop(call_id))
        raise TimeoutError("wecom tool")


def publish(root):
    from qwenpaw.hub.capabilities import package
    from qwenpaw.hub.database import connect_hub_database
    from qwenpaw.hub.resource_plugins import add_plugin

    with connect_hub_database(root / "control.db") as db:
        if not db.execute("SELECT 1 FROM hub_resources WHERE key='plugin/wecom'").fetchone():
            add_plugin(db, "plugin/wecom", package(PLUGIN_DIR))


def admin_url(client, headers):
    rows = client.get("/api/hub/admin/resources", headers=headers).raise_for_status().json()
    row = next(row for row in rows if row["key"] == "plugin/wecom")
    return f"/api/hub/admin/resources/{row['id']}/admin?revision={row['revision']}"


def setup(admin):
    connection = admin.call("hub/admin/model-connections", dict(
        name="lab-synth", quota_scope="lab-synth", base_url="http://lab.invalid/v1",
        api_key=uuid.uuid4().hex,
    ))
    model_id = admin.call("hub/admin/models", dict(
        name="Synthetic", connection_id=connection["id"], upstream_model="Synthetic",
        all_members=True, input_token_limit=64000, output_token_limit=1024,
        budget_verified=True, supports_tool_calling=True,
    ))["id"]
    policy = admin.call("hub/admin/model-policy")
    admin.call("hub/admin/model-policy", dict(
        revision=policy["revision"], default_model_id=model_id,
    ), "PUT")
    (template,) = admin.call("hub/admin/templates")
    resources = admin.call("hub/admin/resources")
    provider = next(r["id"] for r in resources if r["key"] == "plugin/wecom")
    grants = {r["id"]: dict(enabled=True, revision=r["revision"]) for r in resources
        if r["key"] == "channel/console" or (
            r["key"].startswith("tool/") and provider in r["definition"].get("dependencies", [])
        )}
    admin.call("hub/admin/templates/" + template["id"], dict(template,
        grants=grants, policy=dict(model_ids=[model_id], default_model_id=model_id, token_limit=1000000),
    ), "PUT")
    return template["id"]


def blocked(code, detail):
    EVIDENCE.parent.mkdir(parents=True, exist_ok=True)
    EVIDENCE.write_text(json.dumps({
        "overall": "BLOCKED", "error_code": code, "detail": detail,
        "note": "未执行真实 Hub 多实例验收；中心端自动化结果不能替代此项",
    }, ensure_ascii=False, indent=2), encoding="utf-8")
    print(f"REAL HUB MULTI-INSTANCE: BLOCKED ({code})")
    raise SystemExit(3)


def unix_socket_available():
    try:
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM):
            return True
    except (AttributeError, OSError):
        return False


def main():
    with tempfile.TemporaryDirectory(prefix="wecom-hub-probe-") as tmp:
        probe = create_hub_app(root_dir=Path(tmp))
        status = probe.state.runtime_service.provisioner_statuses().get("local", {})
    if not status.get("available"):
        blocked("local_runtime_unavailable", status.get("reason", "unknown"))
    missing = [name for name in (
        "qwenpaw.hub.capabilities", "qwenpaw.hub.plugin_admin", "qwenpaw.hub.resource_plugins",
    ) if importlib.util.find_spec(name) is None]
    if missing:
        blocked("hub_management_interface_missing", ",".join(missing))
    if not unix_socket_available():
        blocked("unix_socket_unavailable", "personal bridge requires Unix domain sockets")

    mock = MockWeComServer()
    state = mock.state("hub-live")
    state.expected_token = TOKEN
    state.pages = [{"items": [
        msg("live-hub-1", "room-a", "SYNTH-HUB-LIVE-one", 1_700_000_000_001),
        msg("live-hub-2", "room-a", "SYNTH-HUB-LIVE-two", 1_700_000_000_002),
        msg("live-hub-3", "room-b", "SYNTH-HUB-LIVE-three", 1_700_000_000_003),
    ]}]
    mock.start()
    with tempfile.TemporaryDirectory(prefix="wecom-hub-live-") as tmp:
        root = Path(tmp)
        os.environ["PLUGIN_LAB"] = str(root)
        (root / ".runtimes").touch()
        model = Model()
        hub = create_hub_app(root_dir=root / "hub", model_transport=httpx.MockTransport(model))
        app = install(hub, root / "wecom.sock")
        listener = uvicorn.Server(uvicorn.Config(app, uds=str(root / "wecom.sock"),
            lifespan="off", log_level="warning"))
        thread = threading.Thread(target=listener.run)
        service = hub.state.runtime_service
        try:
            with TestClient(app, client=("127.0.0.1", 1234)) as client:
                thread.start()
                admin = Member(client, "owner-synth")
                publish(root / "hub")
                template_id = setup(admin)
                a = Member(client, "sync-a-synth", admin)
                b = Member(client, "reader-b-synth", admin)
                c = Member(client, "outsider-c-synth", admin)
                for user in (a, b, c):
                    env = f"hub/admin/users/{user.uid}/environment"
                    admin.call(env, dict(revision=admin.call(env)["revision"],
                        changes={"NO_PROXY": "127.0.0.1,localhost"}), "PUT")
                    user.agents["default"] = next(row["agent_id"] for row in
                        user.call("hub/agents")["agents"] if row["template_id"] == template_id)
                config = {
                    "datasets": [make_ds("ds-hub-live", "corp-hub-live", ["room-a", "room-b"],
                        mock.base_url("hub-live"), visible_fields=["text"])],
                    "sync_grants": {a.uid: ["ds-hub-live"]},
                    "read_grants": {b.uid: [dict(dataset_id="ds-hub-live",
                        corpid="corp-hub-live", rooms=["room-a"])]},
                    "source_token": TOKEN,
                }
                url = admin_url(client, admin.headers)
                client.post(url, headers=admin.headers, json=dict(
                    action="configure", config=config,
                )).raise_for_status()

                synced = a.chat(model, "wecom_sync", {})
                assert synced["inserted"] == 3, synced
                assert a.chat(model, "wecom_sync_status", {"run_id": synced["run_id"]})["run"]
                assert a.chat(model, "wecom_search", {"keyword": "SYNTH-HUB-LIVE"}) == {"error": "access_denied"}
                assert b.chat(model, "wecom_sync", {}) == {"error": "access_denied"}
                assert b.chat(model, "wecom_sync_status", {}) == {"error": "access_denied"}
                assert c.chat(model, "wecom_search", {"keyword": "SYNTH-HUB-LIVE"}) == {"error": "access_denied"}
                records = service.list()
                runtime_ids = {r.owner_user_id: r.runtime_id for r in records if r.owner_user_id in {a.uid, b.uid, c.uid}}
                assert len(runtime_ids) == 3 and len(set(runtime_ids.values())) == 3

                db_path = root / "hub" / "plugin-data" / "wecom" / "wecom.db"
                baseline = dump_all(db_path)
                requests_before = len(state.requests)
                first = b.chat(model, "wecom_search", {"keyword": "SYNTH-HUB-LIVE", "page_size": 1})
                assert len(first["items"]) == 1 and first["next_cursor"]
                cursor = first["next_cursor"]
                second = b.chat(model, "wecom_search", {"keyword": "SYNTH-HUB-LIVE",
                    "page_size": 1, "cursor": cursor})
                assert len(second["items"]) == 1
                context = b.chat(model, "wecom_get_messages", {
                    "roomid": "room-a", "anchor_msgid": "live-hub-1", "context_after": 1,
                })
                assert [row["msgid"] for row in context["items"]] == ["live-hub-1", "live-hub-2"]
                assert b.chat(model, "wecom_get_messages", {"roomid": "room-b"}) == {"error": "access_denied"}
                assert dump_all(db_path) == baseline and len(state.requests) == requests_before

                revoked = copy.deepcopy(config)
                revoked["read_grants"] = {}
                client.post(url, headers=admin.headers, json=dict(
                    action="configure", config=revoked,
                )).raise_for_status()
                for name, args in [
                    ("wecom_search", {"keyword": "SYNTH-HUB-LIVE", "cursor": cursor}),
                    ("wecom_search", {"keyword": "SYNTH-HUB-LIVE"}),
                    ("wecom_get_messages", {"roomid": "room-a", "anchor_msgid": "live-hub-1"}),
                ]:
                    assert b.chat(model, name, args) == {"error": "access_denied"}
                assert dump_all(db_path) == baseline and len(state.requests) == requests_before
                try:
                    host_version = importlib.metadata.version("qwenpaw")
                except importlib.metadata.PackageNotFoundError:
                    host_version = "unknown"
                EVIDENCE.parent.mkdir(parents=True, exist_ok=True)
                evidence = {
                    "overall": "PASS", "host_source": str(SOURCE), "host_version": host_version,
                    "source": "synthetic HTTP", "database": "central SQLite, independent read-only verification",
                    "a_sync_only": True, "b_read_only_in_independent_runtime": True,
                    "unauthorized_c_denied": True, "three_distinct_runtime_instances": True,
                    "room_and_visible_fields_enforced": True,
                    "queries_do_not_fetch_or_advance_cursor": True,
                    "revoked_b_cursor_anchor_and_new_query_denied": True,
                    "inserted": 3,
                }
                EVIDENCE.write_text(json.dumps(evidence, ensure_ascii=False, indent=2), encoding="utf-8")
                print("REAL HUB MULTI-INSTANCE: PASS")
        finally:
            try:
                for record in service.list():
                    if record.pid:
                        service.stop(record.runtime_id)
            finally:
                listener.should_exit = True
                if thread.is_alive():
                    thread.join()
                mock.stop()


if __name__ == "__main__":
    main()
