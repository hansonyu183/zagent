"""Hub quote_mark_sent 中心送达门槛：非 sent 或不匹配内容均拒绝落库。"""
from __future__ import annotations

import asyncio
import os
import site
import sys
import tempfile
from pathlib import Path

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

from qwenpaw.hub.control_app import create_hub_app  # noqa: E402
from quote_hub.combined import install_quote_stack  # noqa: E402

UID = "clerk-delivery-synth"
ROOM = "room-delivery-synth"
ITEMS = [{"product": "合成商品", "unit": "千克", "spec": "spec-a", "unit_price": "10.00"}]


async def make_approved(quote_control, msgid):
    args = {
        "roomid": ROOM, "source_msgid": msgid, "items": ITEMS,
        "price_basis": "oit-synthetic", "text": f"报价文本-{msgid}", "valid_until": "2026-12-31",
    }
    created, err = await quote_control.invoke(UID, "quote_create", args)
    assert not err and created["status"] == "pending", created
    approved, cerr = quote_control.console_confirm(UID, {
        "draft_id": created["draft_id"], "revision": created["revision"],
        "content_hash": created["content_hash"], "confirmed": True,
    })
    assert not cerr and approved["status"] == "approved", approved
    return approved, args


async def main():
    with tempfile.TemporaryDirectory(prefix="quote-delivery-gate-") as tmp:
        root = Path(tmp)
        hub = create_hub_app(root_dir=root / "hub")
        app = install_quote_stack(hub, root / "stack.sock")
        wecom_store = app.state.wecom_control.store
        quote_control = app.state.quote_control
        quote_control.configure({"room_customers": [{"roomid": ROOM, "customer_id": "cust-synth"}]})
        try:
            # 未审通过本身也不能标记。
            pending_args = {
                "roomid": ROOM, "source_msgid": "msg-unapproved", "items": ITEMS,
                "price_basis": "oit-synthetic", "text": "未审文本", "valid_until": "2026-12-31",
            }
            pending, _ = await quote_control.invoke(UID, "quote_create", pending_args)
            result, err = await quote_control.invoke(UID, "quote_mark_sent", {"draft_id": pending["draft_id"]})
            assert err and result["error"] == "draft_not_approved", result

            for index, scenario in enumerate(("not_found", "pending", "failed", "unknown", "content_mismatch")):
                msgid = f"msg-gate-{index}"
                approved, _ = await make_approved(quote_control, msgid)
                entry = None
                if scenario != "not_found":
                    body = approved["text"] + ("-其他内容" if scenario == "content_mismatch" else "")
                    wecom_store.enqueue_outbox(msgid, "quote", ROOM, body)
                    entry = wecom_store.get_outbox(msgid, "quote", ROOM)
                    if scenario == "content_mismatch":
                        wecom_store.mark_outbox([entry["id"]], "sent")
                    elif scenario != "pending":
                        wecom_store.mark_outbox([entry["id"]], scenario)

                result, err = await quote_control.invoke(
                    UID, "quote_mark_sent", {"draft_id": approved["draft_id"]},
                )
                assert err, (scenario, result)
                expected_error = "delivery_not_sent" if scenario != "content_mismatch" else "delivery_not_sent"
                assert result["error"] == expected_error, (scenario, result)
                if scenario == "not_found":
                    assert result["delivery_status"] == "not_found"
                elif scenario != "content_mismatch":
                    assert result["delivery_status"] == scenario
                else:
                    assert result["delivery_status"] == "content_mismatch"
                current = quote_control.store.get(UID, approved["draft_id"])
                assert current["status"] == "approved" and current["confirmed_by"] == UID

            # 核验函数缺失时 fail closed，不允许退回旧逻辑。
            approved_unavailable, _ = await make_approved(quote_control, "msg-no-verifier")
            saved_verifier = quote_control.delivery_status
            quote_control.delivery_status = None
            try:
                result, err = await quote_control.invoke(
                    UID, "quote_mark_sent", {"draft_id": approved_unavailable["draft_id"]},
                )
                assert err and result["error"] == "delivery_verification_unavailable"
                assert quote_control.store.get(UID, approved_unavailable["draft_id"])["status"] == "approved"
            finally:
                quote_control.delivery_status = saved_verifier

            # 唯一允许路径：当前批准文本与 outbox 完全一致且实际为 sent。
            approved_ok, _ = await make_approved(quote_control, "msg-sent-ok")
            wecom_store.enqueue_outbox("msg-sent-ok", "quote", ROOM, approved_ok["text"])
            entry = wecom_store.get_outbox("msg-sent-ok", "quote", ROOM)
            wecom_store.mark_outbox([entry["id"]], "sent")
            result, err = await quote_control.invoke(
                UID, "quote_mark_sent", {"draft_id": approved_ok["draft_id"]},
            )
            assert not err and result["status"] == "sent", result
            print("QUOTE MARK_SENT DELIVERY GATE: PASS (7 scenarios)")
        finally:
            quote_control.close()
            app.state.wecom_control.close()


if __name__ == "__main__":
    asyncio.run(main())
