"""真实 Unix domain socket 组合验收：OIT + wecom + quote 中心和个人桥。

适用于 macOS/Linux，使用 uvicorn --uds 真实监听，个人插件 handler 默认 UDS transport
连接同一个 socket；OIT 用未配置契约的合成中心验证身份入口，wecom/quote 跑完整合成流程。
不需要真实 OIT、真实企微或任何外部凭证。

运行前先分别执行 plugins/wecom/build.py 与 plugins/quote/build.py。
可选环境变量：OIT_SOURCE（包含 plugins/oit 的目录时自动加入 sys.path）、
COMBINED_UDS_EVIDENCE_OUT（证据输出路径）。非 AF_UNIX 平台明确返回 BLOCKED=3。
"""
from __future__ import annotations

import asyncio
import hashlib
import importlib.util
import json
import os
import site
import socket as socket_module
import sys
import tempfile
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from types import SimpleNamespace

HERE = Path(__file__).resolve().parent
QUOTE_DIR = HERE.parent
PLUGINS_DIR = QUOTE_DIR.parent
REPO_DIR = QUOTE_DIR.parents[1]
WECOM_DIR = PLUGINS_DIR / "wecom"
OIT_DIR = PLUGINS_DIR / "oit"

site.addsitedir(r"D:/Program Files/QwenPaw Desktop/binaries/channel-runtime/site")
source = Path(os.environ.get("QWENPAW_SOURCE", ""))
for candidate in (source / "src", source):
    if candidate.is_dir() and (candidate / "qwenpaw").is_dir():
        sys.path.insert(0, str(candidate))
        break
for path in (REPO_DIR / "packages", PLUGINS_DIR, QUOTE_DIR, WECOM_DIR, OIT_DIR):
    if path.is_dir():
        sys.path.insert(0, str(path))


def load_module(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    assert spec and spec.loader
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


wecom_personal = load_module("wecom_personal_uds", WECOM_DIR / "main.py")
quote_personal = load_module("quote_personal_uds", QUOTE_DIR / "main.py")
oit_personal = load_module("oit_personal_uds", OIT_DIR / "main.py")
mock_module = load_module("wecom_mock_uds", WECOM_DIR / "tests" / "mock_source.py")

import httpx  # noqa: E402
import uvicorn  # noqa: E402
from qwenpaw.hub.control_app import create_hub_app  # noqa: E402
from qwenpaw.hub.models import RuntimeState  # noqa: E402
from quote_hub.combined import install_quote_stack  # noqa: E402

ROOM = "room-uds-synthetic"
CORP = "corp-uds-synthetic"
DS = "ds-uds-synthetic"
CUSTOMER = "customer-uds-synthetic"
PRODUCT = "product-uds-synthetic"
SOURCE_TOKEN = "source-token-uds-synthetic"
INTERNAL_TOKEN = "internal-runtime-token-uds-synthetic"
VALID_UNTIL = "2026-12-31"


def data_of(result):
    return json.loads("".join(getattr(block, "text", "") or "" for block in result.content))


class Webhook:
    def __init__(self):
        self.bodies = []
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_args):
                return

            def do_POST(self):
                length = int(self.headers.get("Content-Length", "0"))
                outer.bodies.append(json.loads(self.rfile.read(length))["text"]["content"])
                payload = json.dumps({"errcode": 0}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.httpd.daemon_threads = True

    @property
    def url(self):
        host, port = self.httpd.server_address[:2]
        return f"http://{host}:{port}/webhook-synthetic"

    def start(self):
        import threading
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()

    def stop(self):
        self.httpd.shutdown()
        self.httpd.server_close()


def msg(msgid: str, text: str, seq: int):
    return {
        "msgid": msgid, "roomid": ROOM, "corpid": CORP, "msgtime": 1_700_000_000_000 + seq,
        "msgtype": "text", "seq": seq, "version": "v1", "from": "sender-synthetic",
        "text": {"content": text},
    }


async def main():
    if not hasattr(socket_module, "AF_UNIX") or sys.platform == "win32":
        print(json.dumps({"overall": "BLOCKED", "error_code": "af_unix_unavailable"}))
        return 3
    t0 = time.monotonic()
    checks = {}
    old_env = dict(os.environ)
    mock = mock_module.MockWeComServer()
    state = mock.state("uds")
    state.expected_token = SOURCE_TOKEN
    state.pages = [{"items": [msg("uds-msg-1", "合成白电油 140千克 什么价", 1)]}]
    webhook = Webhook()
    mock.start()
    webhook.start()
    server = None
    server_task = None
    try:
        with tempfile.TemporaryDirectory(prefix="combined-uds-") as tmp:
            root = Path(tmp)
            socket_path = root / "shared.sock"
            contracts = root / "contracts"
            contracts.mkdir()
            hub = create_hub_app(root_dir=root / "hub")
            service = hub.state.runtime_service
            records = {}
            service.credential_provider = lambda _record: {
                "QWENPAW_RUNTIME_INTERNAL_TOKEN": INTERNAL_TOKEN,
            }
            original_get = service.get
            service.get = lambda rid: records[rid] if rid in records else original_get(rid)

            def runtime_api(request):
                if request.headers.get("X-QwenPaw-Runtime-Token") != INTERNAL_TOKEN:
                    return httpx.Response(403)
                return httpx.Response(200, json={"enabled": True, "loaded": True})

            app = install_quote_stack(
                hub, socket_path, contracts=contracts,
                runtime_transport=httpx.MockTransport(runtime_api),
            )
            config = uvicorn.Config(
                app, uds=str(socket_path), lifespan="on", log_level="warning",
            )
            server = uvicorn.Server(config)
            server_task = asyncio.create_task(server.serve())
            try:
                for _ in range(200):
                    if server.started:
                        break
                    if server_task.done():
                        raise RuntimeError("uds_server_failed_to_start")
                    await asyncio.sleep(0.05)
                assert server.started and socket_path.exists()

                transport = httpx.AsyncHTTPTransport(uds=str(socket_path))
                async with httpx.AsyncClient(transport=transport, base_url="http://localhost") as console:
                    login = (await console.post("/api/auth/register", json={
                        "username": "uds-owner-synth", "password": "test-only-password",
                    })).raise_for_status().json()
                    uid = login["user"]["user_id"]
                    record = SimpleNamespace(
                        runtime_id="runtime-uds-synth", tenant_id="personal-" + uid,
                        owner_user_id=uid, state=RuntimeState.RUNNING,
                        host="127.0.0.1", port=18083,
                    )
                    records[record.runtime_id] = record
                    env = service.credential_provider(record)
                    assert env["OIT_BRIDGE_SOCKET"] == env["WECOM_BRIDGE_SOCKET"] == env["QUOTE_BRIDGE_SOCKET"] == str(socket_path)
                    os.environ.update(env)
                    os.environ["QWENPAW_TENANT_ID"] = record.tenant_id
                    os.environ["QWENPAW_RUNTIME_ID"] = record.runtime_id

                    wnames = ("wecom_sync", "wecom_sync_status", "wecom_search",
                              "wecom_get_messages", "wecom_send", "wecom_send_status")
                    qnames = ("quote_create", "quote_list", "quote_get", "quote_update",
                              "quote_reject", "quote_confirm", "quote_mark_sent")
                    # 不传 transport，验证个人插件默认 UDS transport 真实连接同一 socket。
                    wh = {name: wecom_personal.make_bridge_handler(name) for name in wnames}
                    qh = {name: quote_personal.make_bridge_handler(name) for name in qnames}
                    oit_tool = oit_personal.handler("oit_apis")
                    ctx = SimpleNamespace(identity=SimpleNamespace(user_id="forged", channel="wecom"))

                    async def wcall(name, args):
                        result = await wh[name](ctx, args)
                        return data_of(result), result.is_error

                    async def qcall(name, args):
                        result = await qh[name](ctx, args)
                        return data_of(result), result.is_error

                    # OIT 与报价工具共用同一线程运行时凭据和 socket；未授权请求在真实 UDS 上拒绝。
                    raw_unauth = await httpx.AsyncClient(transport=httpx.AsyncHTTPTransport(uds=str(socket_path)))
                    async with raw_unauth as unauth_client:
                        assert (await unauth_client.post("/wecom/tool", json={})).status_code == 403
                        assert (await unauth_client.post("/quote/tool", json={})).status_code == 403
                        assert (await unauth_client.post("/oit/tool", json={})).status_code == 403
                    oit_response = await oit_tool(ctx, {"ledger": "ky"})
                    oit_text = "".join(getattr(b, "text", "") or "" for b in oit_response.content)
                    assert "无法核验身份或连接 OIT 插件" not in oit_text
                    checks["one_real_uds_for_oit_wecom_quote"] = True

                    wecom_control = app.state.wecom_control
                    quote_control = app.state.quote_control
                    wecom_control.configure({
                        "datasets": [{
                            "id": DS, "corpid": CORP, "scopes": [ROOM], "start_cursor": "",
                            "persist_body": True, "persist_fields": ["text"], "visible_fields": ["text"],
                            "source": {"base_url": mock.base_url("uds"), "timeout_seconds": 10},
                        }],
                        "source_token": SOURCE_TOKEN,
                        "sync_grants": {uid: [DS]},
                        "read_grants": {uid: [{"dataset_id": DS, "corpid": CORP, "rooms": [ROOM]}]},
                        "send_grants": {uid: [ROOM]},
                        "schedule": {"enabled": False},
                        "outbound": {"enabled": True, "auto_ack": False,
                                     "targets": [{"roomid": ROOM, "secret_ref": "WH_UDS"}]},
                        "outbound_secrets": {"WH_UDS": webhook.url},
                    })
                    quote_control.configure({"room_customers": [{"roomid": ROOM, "customer_id": CUSTOMER}]})

                    synced, err = await wcall("wecom_sync", {"dataset_id": DS})
                    assert not err and synced["inserted"] == 1, synced
                    found, err = await wcall("wecom_search", {"roomid": ROOM, "keyword": "白电油"})
                    assert not err and len(found["items"]) == 1 and found["items"][0]["msgid"] == "uds-msg-1"
                    items = [{"product_id": PRODUCT, "product": "合成白电油", "unit": "千克",
                              "spec": "spec-uds", "unit_price": "12.34", "quantity": 140, "amount": 1727.6}]
                    quote_text = f"合成白电油 千克 12.34 元；本报价 {VALID_UNTIL} 内有效，以正式订单为准。"
                    create_args = {
                        "roomid": ROOM, "source_msgid": "uds-msg-1", "items": items,
                        "price_basis": "oit-uds-synthetic", "text": quote_text, "valid_until": VALID_UNTIL,
                    }
                    created, err = await qcall("quote_create", create_args)
                    assert not err and created["status"] == "pending", created
                    did = created["draft_id"]
                    # 未审不调用发送；模型确认被拒。
                    draft = (await qcall("quote_get", {"draft_id": did}))[0]["draft"]
                    assert not wecom_control.store.outbox_summary() and webhook.bodies == []
                    model_confirm, model_err = await qcall("quote_confirm", {
                        "draft_id": did, "revision": draft["revision"],
                        "content_hash": draft["content_hash"], "confirmed": True,
                    })
                    assert model_err and model_confirm["error"] == "console_confirmation_required"
                    checks["sync_and_unapproved_no_send_on_uds"] = True

                    confirm_body = {
                        "draft_id": did, "revision": draft["revision"],
                        "content_hash": draft["content_hash"], "confirmed": True,
                    }
                    confirmed = await console.post(
                        "/quote/console/confirm", json=confirm_body,
                        headers={"Authorization": "Bearer " + login["token"]},
                    )
                    assert confirmed.status_code == 200 and confirmed.json()["status"] == "approved"
                    queued, qerr = await wcall("wecom_send", {
                        "roomid": ROOM, "text": confirmed.json()["text"],
                        "kind": "quote", "source_key": "uds-msg-1",
                    })
                    assert not qerr and queued["status"] == "queued"
                    deadline = time.monotonic() + 15
                    while time.monotonic() < deadline:
                        status, serr = await wcall("wecom_send_status", {
                            "roomid": ROOM, "kind": "quote", "source_key": "uds-msg-1",
                        })
                        assert not serr, status
                        if status["status"] == "sent":
                            break
                        assert status["status"] in {"pending", "sending"}, status
                        await asyncio.sleep(0.2)
                    assert status["status"] == "sent" and len(webhook.bodies) == 1
                    before_mark = (await qcall("quote_get", {"draft_id": did}))[0]["draft"]
                    assert before_mark["status"] == "approved"
                    marked, merr = await qcall("quote_mark_sent", {"draft_id": did})
                    assert not merr and marked["status"] == "sent"
                    checks["console_approval_and_verified_delivery_on_uds"] = True

                    duplicate, derr = await qcall("quote_create", create_args)
                    assert not derr and duplicate == {"status": "duplicate"}
                    replay_send, rerr = await wcall("wecom_send", {
                        "roomid": ROOM, "text": quote_text, "kind": "quote", "source_key": "uds-msg-1",
                    })
                    assert not rerr and replay_send["status"] == "duplicate"
                    await asyncio.sleep(2.2)  # 跨过后台出站 tick，确认不重发
                    assert len(webhook.bodies) == 1 and wecom_control.store.outbox_summary() == {"sent": 1}
                    checks["quote_and_outbox_replay_dedup_on_uds"] = True

                evidence = {
                    "overall": "PASS",
                    "transport": "real uvicorn Unix domain socket with default personal UDS transports",
                    "platform": sys.platform,
                    "checks": checks,
                    "passed": len(checks), "total": len(checks),
                    "packages": {
                        name: hashlib.sha256((PLUGINS_DIR / name / "dist" / f"{name}.zip").read_bytes()).hexdigest()
                        for name in ("wecom", "quote")
                    },
                    "elapsed_seconds": round(time.monotonic() - t0, 2),
                    "scope": "合成来源、合成 OIT 身份入口和合成 webhook；不代表真实群/OIT 联验",
                }
                out = Path(os.environ.get(
                    "COMBINED_UDS_EVIDENCE_OUT",
                    str(PLUGINS_DIR / "quote" / "dist" / "combined-uds-evidence.json"),
                ))
                out.parent.mkdir(parents=True, exist_ok=True)
                out.write_text(json.dumps(evidence, ensure_ascii=False, indent=2), encoding="utf-8")
                print(json.dumps(evidence, ensure_ascii=False, indent=2))
                return 0
            finally:
                if server is not None:
                    server.should_exit = True
                if server_task is not None:
                    try:
                        await asyncio.wait_for(server_task, timeout=15)
                    except (asyncio.TimeoutError, asyncio.CancelledError):
                        server_task.cancel()
    finally:
        mock.stop()
        webhook.stop()
        os.environ.clear()
        os.environ.update(old_env)


if __name__ == "__main__":
    raise SystemExit(asyncio.run(main()))
