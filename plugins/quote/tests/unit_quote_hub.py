"""Hub 中心报价库：跨个人调用去重、所有权隔离与控制台专用确认。"""
from __future__ import annotations

import asyncio
import os
import site
import sys
import tempfile
from pathlib import Path

SOURCE = Path(os.environ.get("QWENPAW_SOURCE", ""))
for candidate in (SOURCE / "src", SOURCE):
    if candidate.is_dir() and (candidate / "qwenpaw").is_dir():
        sys.path.insert(0, str(candidate))
        break
site.addsitedir(r"D:/Program Files/QwenPaw Desktop/binaries/channel-runtime/site")
HERE = Path(__file__).resolve().parent
PLUGIN_DIR = HERE.parent
sys.path.insert(0, str(PLUGIN_DIR))
sys.path.insert(0, str(PLUGIN_DIR.parent.parent / "packages"))

from qwenpaw.hub.control_app import create_hub_app  # noqa: E402
from quote_hub.control import QuoteControl  # noqa: E402

ITEMS = [{"product": "合成商品", "unit": "桶", "unit_price": "10.00"}]


async def main():
    with tempfile.TemporaryDirectory(prefix="quote-hub-unit-") as tmp:
        root = Path(tmp)
        hub = create_hub_app(root_dir=root / "hub")
        control = QuoteControl(
            hub.state.auth_service.credential_vault,
            root / "central" / "quote.db",
        )
        try:
            control.configure({"room_customers": [{"roomid": "room-a", "customer_id": "cust-a"}]})
            args = {
                "roomid": "room-a", "source_msgid": "msg-shared", "items": ITEMS,
                "price_basis": "oit:synthetic", "text": "合成商品 10 元/桶",
                "valid_until": "2026-12-25",
            }
            created, error = await control.invoke("clerk-a", "quote_create", args)
            assert not error and created["status"] == "pending"
            assert created["revision"] == 1 and len(created["content_hash"]) == 64

            # 两个个人运行时都进入同一中心库；第二个不能重复建单或看到第一个的草稿。
            duplicate, error = await control.invoke("clerk-b", "quote_create", args)
            assert not error and duplicate == {"status": "duplicate"}
            listed, error = await control.invoke("clerk-b", "quote_list", {})
            assert not error and listed == {"drafts": []}
            denied, error = await control.invoke(
                "clerk-b", "quote_get", {"draft_id": created["draft_id"]},
            )
            assert error and denied == {"error": "access_denied"}

            # 模型工具桥不能替代控制台本人确认。
            model_confirm, error = await control.invoke("clerk-a", "quote_confirm", {
                "draft_id": created["draft_id"], "revision": 1,
                "content_hash": created["content_hash"], "confirmed": True,
            })
            assert error and model_confirm == {"error": "console_confirmation_required"}
            pending, error = await control.invoke(
                "clerk-a", "quote_get", {"draft_id": created["draft_id"]},
            )
            assert not error and pending["draft"]["status"] == "pending"

            # 只有显式控制台入口才调用这个受信方法，并绑定当前内容版本。
            denied = control.console_confirm("clerk-b", {
                "draft_id": created["draft_id"], "revision": 1,
                "content_hash": created["content_hash"], "confirmed": True,
            })
            assert denied == ({"error": "access_denied"}, True)
            stale = control.console_confirm("clerk-a", {
                "draft_id": created["draft_id"], "revision": 2,
                "content_hash": created["content_hash"], "confirmed": True,
            })
            assert stale == ({"error": "confirmation_stale"}, True)
            approved, error = control.console_confirm("clerk-a", {
                "draft_id": created["draft_id"], "revision": 1,
                "content_hash": created["content_hash"], "confirmed": True,
            })
            assert not error and approved["status"] == "approved"
            assert approved["confirmed_by"] == "clerk-a"
            print("QUOTE HUB CENTRAL STORE: PASS")
        finally:
            control.close()


if __name__ == "__main__":
    asyncio.run(main())
