"""wecom 0.4.0 + quote 0.3.0 组合中心全链路回归（全部合成数据）。

真实组合 Hub 控制面、personal_caller 鉴权、两套个人桥 handler、中心 SQLite、HTTP 合成来源、
HTTP 合成 webhook 与已登录控制台确认路由；模型桥不能代替本人审价。Windows 无 AF_UNIX，
因此桥请求经同一组合 ASGI 应用传输，不把本结果表述为真实 Unix socket 三实例联验。
"""
from __future__ import annotations

import asyncio
import hashlib
import importlib.util
import json
import os
import site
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

site.addsitedir(r"D:/Program Files/QwenPaw Desktop/binaries/channel-runtime/site")
source = Path(os.environ.get("QWENPAW_SOURCE", ""))
for candidate in (source / "src", source):
    if candidate.is_dir() and (candidate / "qwenpaw").is_dir():
        sys.path.insert(0, str(candidate))
        break
for path in (REPO_DIR / "packages", PLUGINS_DIR, QUOTE_DIR, WECOM_DIR):
    sys.path.insert(0, str(path))

import httpx  # noqa: E402
from qwenpaw.hub.control_app import create_hub_app  # noqa: E402
from qwenpaw.hub.models import RuntimeState  # noqa: E402
from quote_hub.combined import install_quote_stack  # noqa: E402


def load_module(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    assert spec and spec.loader
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


wecom_personal = load_module("wecom_personal_combined", WECOM_DIR / "main.py")
quote_personal = load_module("quote_personal_combined", QUOTE_DIR / "main.py")
mock_module = load_module("wecom_mock_combined", WECOM_DIR / "tests" / "mock_source.py")

ROOM = "room-synthetic-combined"
CORP = "corp-synthetic-combined"
DS = "ds-synthetic-combined"
CUSTOMER = "customer-synthetic"
PRODUCT = "product-synthetic"
SOURCE_TOKEN = "source-token-synthetic-combined"
INTERNAL_RUNTIME_TOKEN = "internal-runtime-token-synthetic"
VALID_UNTIL = "2026-12-31"


def data_of(result) -> dict:
    return json.loads("".join(getattr(block, "text", "") or "" for block in result.content))


class RegistrationContext:
    """收集两个插件在 Hub 模式下的真实 register 结果。"""

    def __init__(self):
        self.tools = {}
        self.skills = []
        self.activations = []

    def register_tool(self, spec):
        self.tools[spec.name] = spec.handler

    def register_skills(self, spec):
        self.skills.append(spec)

    def on_activate(self, callback):
        self.activations.append(callback)


def digest(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


class Webhook:
    def __init__(self):
        self.bodies = []
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_args):
                return

            def do_POST(self):
                length = int(self.headers.get("Content-Length", "0"))
                body = json.loads(self.rfile.read(length))
                outer.bodies.append(body["text"]["content"])
                payload = json.dumps({"errcode": 0}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.httpd.daemon_threads = True
        self.thread = None

    @property
    def url(self):
        host, port = self.httpd.server_address[:2]
        return f"http://{host}:{port}/webhook-synthetic"

    def start(self):
        import threading
        self.thread = threading.Thread(target=self.httpd.serve_forever, daemon=True)
        self.thread.start()

    def stop(self):
        self.httpd.shutdown()
        self.httpd.server_close()
        if self.thread:
            self.thread.join(timeout=5)


class SharedAppTransport(httpx.AsyncBaseTransport):
    """个人桥 handler 的 HTTP 请求送入同一个组合中心应用。"""

    def __init__(self, client):
        self.client = client

    async def handle_async_request(self, request):
        content = await request.aread()
        response = await self.client.request(
            request.method, str(request.url), content=content, headers=dict(request.headers),
        )
        return httpx.Response(
            response.status_code, headers=response.headers,
            content=response.content, request=request,
        )


def inquiry_msg(msgid: str, body: str, seq: int) -> dict:
    return {
        "msgid": msgid, "roomid": ROOM, "corpid": CORP,
        "msgtime": 1_700_000_000_000 + seq, "msgtype": "text", "seq": seq,
        "version": "v1", "from": "sender-synthetic", "text": {"content": body},
    }


async def main():
    t0 = time.monotonic()
    checks = {}
    old_env = dict(os.environ)
    mock = mock_module.MockWeComServer()
    state = mock.state("combined")
    state.expected_token = SOURCE_TOKEN
    state.pages = [{"items": [inquiry_msg("msg-inquiry-1", "合成白电油 140千克 什么价", 1)]}]
    webhook = Webhook()
    mock.start()
    webhook.start()
    try:
        with tempfile.TemporaryDirectory(prefix="combined-quote-hub-") as tmp:
            root = Path(tmp)
            hub = create_hub_app(root_dir=root / "hub")
            runtime_service = hub.state.runtime_service
            original_get = runtime_service.get
            original_credential = runtime_service.credential_provider
            records = {}
            runtime_service.credential_provider = lambda _record: {
                "QWENPAW_RUNTIME_INTERNAL_TOKEN": INTERNAL_RUNTIME_TOKEN,
            }

            def get_runtime(rid):
                return records[rid] if rid in records else original_get(rid)

            runtime_service.get = get_runtime

            def runtime_api(request):
                if request.headers.get("X-QwenPaw-Runtime-Token") != INTERNAL_RUNTIME_TOKEN:
                    return httpx.Response(403)
                parts = request.url.path.split("/")
                if len(parts) < 5 or parts[3] not in {"wecom", "quote"} or parts[4] != "status":
                    return httpx.Response(404)
                return httpx.Response(200, json={"enabled": True, "loaded": True})

            runtime_transport = httpx.MockTransport(runtime_api)
            socket_path = root / "shared.sock"
            app = install_quote_stack(
                hub, socket_path, runtime_transport=runtime_transport,
            )
            wecom_control = app.state.wecom_control
            quote_control = app.state.quote_control

            async with app.router.lifespan_context(app):
                async with httpx.AsyncClient(
                    transport=httpx.ASGITransport(app=app), base_url="http://combined.local",
                ) as console:
                    owner_credentials = {
                        "username": "clerk-combined-synth", "password": "test-only-password",
                    }
                    other_credentials = {
                        "username": "other-combined-synth", "password": "test-only-password",
                    }
                    owner_login = (await console.post(
                        "/api/auth/register", json=owner_credentials,
                    )).raise_for_status().json()
                    owner_headers = {"Authorization": "Bearer " + owner_login["token"]}
                    (await console.post(
                        "/api/hub/admin/users", json=other_credentials, headers=owner_headers,
                    )).raise_for_status()
                    other_login = (await console.post(
                        "/api/auth/login", json=other_credentials,
                    )).raise_for_status().json()
                    owner_uid = owner_login["user"]["user_id"]
                    other_uid = other_login["user"]["user_id"]
                    other_headers = {"Authorization": "Bearer " + other_login["token"]}

                    record = SimpleNamespace(
                        runtime_id="runtime-combined-synth",
                        tenant_id="personal-" + owner_uid,
                        owner_user_id=owner_uid,
                        state=RuntimeState.RUNNING,
                        host="127.0.0.1", port=18081,
                    )
                    records[record.runtime_id] = record
                    env_values = runtime_service.credential_provider(record)
                    assert env_values["WECOM_BRIDGE_SOCKET"] == env_values["QUOTE_BRIDGE_SOCKET"]
                    assert env_values["WECOM_BRIDGE_TOKEN"] != env_values["QUOTE_BRIDGE_TOKEN"]
                    os.environ.update(env_values)
                    os.environ["QWENPAW_TENANT_ID"] = record.tenant_id
                    os.environ["QWENPAW_RUNTIME_ID"] = record.runtime_id

                    shared_transport = SharedAppTransport(console)
                    context = SimpleNamespace(identity=SimpleNamespace(
                        user_id="forged-personal-user", channel="wecom",
                    ))
                    wnames = ("wecom_sync", "wecom_sync_status", "wecom_search",
                              "wecom_get_messages", "wecom_send", "wecom_send_status")
                    qnames = ("quote_create", "quote_list", "quote_get", "quote_update",
                              "quote_reject", "quote_confirm", "quote_mark_sent")
                    wctx, qctx = RegistrationContext(), RegistrationContext()
                    w_bridge_factory = wecom_personal.make_bridge_handler
                    q_bridge_factory = quote_personal.make_bridge_handler
                    try:
                        wecom_personal.make_bridge_handler = lambda name: w_bridge_factory(
                            name, transport=shared_transport, socket_path=str(socket_path),
                        )
                        quote_personal.make_bridge_handler = lambda name: q_bridge_factory(
                            name, transport=shared_transport, socket_path=str(socket_path),
                        )
                        wecom_personal.plugin.register(wctx)
                        quote_personal.plugin.register(qctx)
                    finally:
                        wecom_personal.make_bridge_handler = w_bridge_factory
                        quote_personal.make_bridge_handler = q_bridge_factory
                    wh, qh = wctx.tools, qctx.tools
                    assert set(wh) == set(wnames) and set(qh) == set(qnames)
                    assert wctx.activations == [] and qctx.activations == []  # 均不建本地库
                    assert [s.directory for s in qctx.skills] == ["skills"]
                    checks["same_runtime_registers_both_plugins"] = True

                    async def wcall(name, args):
                        result = await wh[name](context, args)
                        return data_of(result), result.is_error

                    async def qcall(name, args):
                        result = await qh[name](context, args)
                        return data_of(result), result.is_error

                    wecom_config = {
                        "datasets": [{
                            "id": DS, "corpid": CORP, "scopes": [ROOM], "start_cursor": "",
                            "persist_body": True, "persist_fields": ["text", "from", "msgtype"],
                            "visible_fields": ["text"],
                            "source": {"base_url": mock.base_url("combined"), "timeout_seconds": 10},
                        }],
                        "source_token": SOURCE_TOKEN,
                        "sync_grants": {owner_uid: [DS]},
                        "read_grants": {owner_uid: [{
                            "dataset_id": DS, "corpid": CORP, "rooms": [ROOM],
                        }]},
                        "send_grants": {owner_uid: [ROOM]},
                        "schedule": {"enabled": False},
                        "outbound": {"enabled": False, "auto_ack": False, "targets": [{
                            "roomid": ROOM, "secret_ref": "WH_SYNTH",
                        }]},
                        "outbound_secrets": {"WH_SYNTH": webhook.url},
                    }
                    # 未审阶段关闭出站，保证负向断言不受后台发送时机影响；审价前再热开启。
                    wecom_control.configure(wecom_config)
                    quote_control.configure({"room_customers": [{
                        "roomid": ROOM, "customer_id": CUSTOMER,
                    }]})

                    # 两个不同临时令牌各自只允许对应插件入口；同一运行时同一 socket 上都能工作。
                    synced, err = await wcall("wecom_sync", {"dataset_id": DS})
                    assert not err and synced["inserted"] == 1, synced
                    found, err = await wcall("wecom_search", {
                        "roomid": ROOM, "keyword": "白电油", "page_size": 10,
                    })
                    assert not err and len(found["items"]) == 1
                    checks["shared_caller_wecom_bridge"] = True

                    # 初始报价草稿为空；wecom 读取结果用于后续询价。
                    initial_quotes, initial_quote_err = await qcall("quote_list", {})
                    assert not initial_quote_err and initial_quotes["drafts"] == []

                    def price_stub(customer_id, product_id):
                        assert (customer_id, product_id) == (CUSTOMER, PRODUCT)
                        return {"spec": "spec-synthetic", "unitPriceYuan": "12.34"}

                    async def read_message(msgid):
                        found, error = await wcall("wecom_search", {
                            "roomid": ROOM, "page_size": 50,
                        })
                        assert not error
                        matches = [x for x in found["items"] if x["msgid"] == msgid]
                        return matches[0]["summary"] if len(matches) == 1 else None

                    async def create_for(msgid):
                        text = await read_message(msgid)
                        if not text or "什么价" not in text or "白电油" not in text:
                            return {"outcome": "silence"}
                        price = price_stub(CUSTOMER, PRODUCT)
                        amount = round(float(price["unitPriceYuan"]) * 140, 2)
                        items = [{
                            "product_id": PRODUCT, "product": "合成白电油", "unit": "千克",
                            "spec": price["spec"], "unit_price": price["unitPriceYuan"],
                            "quantity": 140, "amount": amount,
                        }]
                        quote_text = (
                            f"合成白电油 千克 {price['unitPriceYuan']} 元；140 千克合计 {amount} 元。"
                            f"本报价 {VALID_UNTIL} 内有效，以正式订单为准。"
                        )
                        created, error = await qcall("quote_create", {
                            "roomid": ROOM, "source_msgid": msgid, "items": items,
                            "price_basis": "oit-stub:/eba/v_bb/quote",
                            "text": quote_text, "valid_until": VALID_UNTIL,
                        })
                        assert not error, created
                        if created.get("status") != "duplicate":
                            return {"outcome": created["status"], **created}
                        listed, error = await qcall("quote_list", {})
                        matches = [d for d in listed.get("drafts", [])
                                   if d["roomid"] == ROOM and d["source_msgid"] == msgid]
                        if error or len(matches) != 1:
                            return {"outcome": "duplicate_manual"}
                        return {"outcome": "duplicate", "draft_id": matches[0]["id"],
                                "draft_status": matches[0]["status"]}

                    async def deliver(draft_id):
                        detail, error = await qcall("quote_get", {"draft_id": draft_id})
                        if error or detail["draft"]["status"] != "approved":
                            return "not_approved_no_send"
                        draft = detail["draft"]
                        if draft["status"] == "sent":
                            return "already_sent"
                        sent, error = await wcall("wecom_send", {
                            "roomid": draft["roomid"], "text": draft["text"],
                            "kind": "quote", "source_key": draft["source_msgid"],
                        })
                        assert not error, sent
                        status, error = await wcall("wecom_send_status", {
                            "roomid": draft["roomid"], "kind": "quote",
                            "source_key": draft["source_msgid"],
                        })
                        assert not error, status
                        if status["status"] != "sent":
                            return "delivery_not_sent_no_mark"
                        marked, error = await qcall("quote_mark_sent", {"draft_id": draft_id})
                        assert not error and marked["status"] == "sent", marked
                        return "sent"

                    first = await create_for("msg-inquiry-1")
                    assert first["outcome"] == "pending", first
                    did = first["draft_id"]
                    pending_get, err = await qcall("quote_get", {"draft_id": did})
                    draft = pending_get["draft"]
                    assert not err and draft["items"][0]["unit_price"] == "12.34"
                    assert draft["items"][0]["spec"] == "spec-synthetic"
                    assert await deliver(did) == "not_approved_no_send"
                    assert webhook.bodies == []
                    model_confirm, model_err = await qcall("quote_confirm", {
                        "draft_id": did, "revision": draft["revision"],
                        "content_hash": draft["content_hash"], "confirmed": True,
                    })
                    assert model_err and model_confirm["error"] == "console_confirmation_required"
                    early_mark, early_err = await qcall("quote_mark_sent", {"draft_id": did})
                    assert early_err and early_mark["error"] == "draft_not_approved"
                    assert not wecom_control.store.outbox_summary()
                    checks["unapproved_and_model_confirm_blocked"] = True

                    body = {"draft_id": did, "revision": draft["revision"],
                            "content_hash": draft["content_hash"], "confirmed": True}
                    assert (await console.post("/quote/console/confirm", json=body)).status_code == 401
                    assert (await console.post(
                        "/quote/console/confirm", json=body, headers=other_headers,
                    )).status_code == 403
                    assert (await console.post(
                        "/quote/console/confirm", json=dict(body, revision=2), headers=owner_headers,
                    )).status_code == 409
                    approved_response = await console.post(
                        "/quote/console/confirm", json=body, headers=owner_headers,
                    )
                    approved_response.raise_for_status()
                    assert approved_response.json()["status"] == "approved"
                    checks["authenticated_owner_console_approval"] = True

                    # 审批通过后直接调用个人桥：未入队与排队中也必须拒绝，不能只靠测试函数自律。
                    unqueued_mark, uq_err = await qcall("quote_mark_sent", {"draft_id": did})
                    assert uq_err and unqueued_mark["error"] == "delivery_not_sent"
                    assert unqueued_mark["delivery_status"] == "not_found"
                    assert wecom_control.store.enqueue_outbox(
                        "msg-inquiry-1", "quote", ROOM, approved_response.json()["text"],
                    )
                    pending_mark, pm_err = await qcall("quote_mark_sent", {"draft_id": did})
                    assert pm_err and pending_mark["error"] == "delivery_not_sent"
                    assert pending_mark["delivery_status"] == "pending"
                    pending_check = (await qcall("quote_get", {"draft_id": did}))[0]["draft"]
                    assert pending_check["status"] == "approved"
                    checks["approved_mark_without_delivery_blocked"] = True

                    # 开启中心后台出站；实际 sent 前草稿必须保持 approved，不能提前标记。
                    wecom_config["outbound"]["enabled"] = True
                    wecom_control.configure(wecom_config)
                    deadline = asyncio.get_running_loop().time() + 10
                    while True:
                        delivery, derr = await wcall("wecom_send_status", {
                            "roomid": ROOM, "kind": "quote", "source_key": "msg-inquiry-1",
                        })
                        assert not derr, delivery
                        if delivery["status"] in {"sent", "failed", "unknown"} or asyncio.get_running_loop().time() >= deadline:
                            break
                        await asyncio.sleep(0.2)
                    assert delivery["status"] == "sent", delivery
                    before_mark, err = await qcall("quote_get", {"draft_id": did})
                    assert not err and before_mark["draft"]["status"] == "approved"
                    assert len(webhook.bodies) == 1 and webhook.bodies[0] == approved_response.json()["text"]
                    assert await deliver(did) == "sent"
                    final_get, err = await qcall("quote_get", {"draft_id": did})
                    assert not err and final_get["draft"]["status"] == "sent"
                    checks["delivery_status_gates_mark_sent"] = True

                    # 已发送询价重放：不再次提交 webhook、不改状态。
                    replay = await create_for("msg-inquiry-1")
                    assert replay["outcome"] == "duplicate" and replay["draft_status"] == "sent"
                    status_after_replay, err = await wcall("wecom_send_status", {
                        "roomid": ROOM, "kind": "quote", "source_key": "msg-inquiry-1",
                    })
                    assert not err and status_after_replay["status"] == "sent"
                    assert len(webhook.bodies) == 1 and wecom_control.store.outbox_summary() == {"sent": 1}
                    checks["sent_replay_deduplicated"] = True

                    # 另一用户重放同一条消息只得到 duplicate，且不能读到草稿。
                    other_created, other_err = await quote_control.invoke(other_uid, "quote_create", {
                        "roomid": ROOM, "source_msgid": "msg-inquiry-1",
                        "items": draft["items"], "price_basis": draft["price_basis"],
                        "text": draft["text"], "valid_until": draft["valid_until"],
                    })
                    assert not other_err and other_created == {"status": "duplicate"}
                    other_get, other_error = await quote_control.invoke(
                        other_uid, "quote_get", {"draft_id": did},
                    )
                    assert other_error and other_get == {"error": "access_denied"}
                    checks["cross_owner_duplicate_no_leak"] = True

                    # 第二条询价在待审期间重放：duplicate 只查状态，不调用发送。
                    state.pages.append({"items": [
                        inquiry_msg("msg-inquiry-2", "合成白电油 20千克 什么价", 2),
                        inquiry_msg("msg-chat-1", "今天天气不错", 3),
                    ]})
                    synced2, err = await wcall("wecom_sync", {"dataset_id": DS})
                    assert not err and synced2["inserted"] == 2, synced2
                    second1 = await create_for("msg-inquiry-2")
                    second2 = await create_for("msg-inquiry-2")
                    assert second1["outcome"] == "pending" and second2["outcome"] == "duplicate"
                    assert second2["draft_status"] == "pending" and await deliver(second1["draft_id"]) == "not_approved_no_send"
                    assert (await create_for("msg-chat-1"))["outcome"] == "silence"
                    assert len(webhook.bodies) == 1 and len(wecom_control.store.query_records(
                        "SELECT * FROM outbox", (),
                    )) == 1
                    checks["pending_replay_and_chitchat_no_send"] = True

                    # 自报身份和伪运行时不能越过受信 caller。
                    bad_runtime, bad_err = await qcall("quote_list", {"user_id": other_uid})
                    assert bad_err and bad_runtime["error"] == "access_denied"
                    os.environ["QWENPAW_RUNTIME_ID"] = "runtime-does-not-exist"
                    denied, denied_err = await qcall("quote_list", {})
                    assert denied_err and denied["error"] == "hub_unavailable"
                    os.environ["QWENPAW_RUNTIME_ID"] = record.runtime_id
                    checks["personal_bridge_identity_enforced"] = True

            packages = {}
            for name in ("wecom", "quote"):
                path = PLUGINS_DIR / name / "dist" / f"{name}.zip"
                packages[name] = {"sha256": digest(path), "bytes": path.stat().st_size}
            evidence = {
                "overall": "PASS",
                "test": "wecom + quote shared Hub/personal caller synthetic full flow",
                "bases": {
                    "wecom_219_head": "ad5a36b99f41e63d96e59bd8b8cc5994964eea18",
                    "wecom_203_base": "cca87cc680a3b1ea7015cc0e4da03ee1760be501",
                    "quote_220_head": "d1bd767caba9307b7fd2a3fae264d870cabe8588",
                },
                "packages": packages,
                "transport": "ASGI through shared composed Hub; real AF_UNIX unavailable on Windows",
                "checks": checks,
                "passed": sum(bool(v) for v in checks.values()),
                "total": len(checks),
                "elapsed_seconds": round(time.monotonic() - t0, 2),
                "not_verified": [
                    "真实 Unix domain socket 传输（Windows asyncio 不提供 create_unix_server）",
                    "真实企微群、真实 OIT 报价、真实共享 Hub 多实例部署",
                ],
            }
            out = Path(os.environ.get(
                "COMBINED_EVIDENCE_OUT", str(PLUGINS_DIR / "quote" / "dist" / "combined-hub-evidence.json"),
            ))
            out.parent.mkdir(parents=True, exist_ok=True)
            out.write_text(json.dumps(evidence, ensure_ascii=False, indent=2), encoding="utf-8")
            print(json.dumps(evidence, ensure_ascii=False, indent=2))
            return 0
    finally:
        mock.stop()
        webhook.stop()
        os.environ.clear()
        os.environ.update(old_env)


if __name__ == "__main__":
    raise SystemExit(asyncio.run(main()))
