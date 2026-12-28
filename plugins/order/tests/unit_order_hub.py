"""#221 Hub 中心去重与并发归属：两个个人运行时只能产生一个写单候选。"""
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
from order_hub.control import OrderControl  # noqa: E402

ITEMS = [{"product_id": "P1", "product": "合成商品", "spec": "140.0",
          "unit_price": "10.000000", "buckets": 1}]


async def main():
    with tempfile.TemporaryDirectory(prefix="order-hub-unit-") as tmp:
        root = Path(tmp)
        hub = create_hub_app(root_dir=root / "hub")
        control = OrderControl(root / "central" / "order.db")
        try:
            args = {"roomid": "room-a", "source_msgid": "msg-shared", "customer_id": "cust-a",
                    "items": ITEMS, "price_basis": "oit:synth", "note": "合成报单"}
            first, second = await asyncio.gather(
                control.invoke("clerk-a", "order_create", args),
                control.invoke("clerk-b", "order_create", args),
            )
            responses = [first[0], second[0]]
            assert sorted(r["status"] for r in responses) == ["duplicate", "pending"]
            winner = next(r for r in responses if r["status"] == "pending")
            other = "clerk-b" if winner is responses[0] else "clerk-a"
            owner = "clerk-a" if other == "clerk-b" else "clerk-b"
            did = winner["draft_id"]

            # 另一实例无法看到草稿、确认或补录，重复消息也不泄露原草稿。
            assert await control.invoke(other, "order_list", {}) == ({"drafts": []}, False)
            denied, error = await control.invoke(other, "order_get", {"draft_id": did})
            assert error and denied == {"error": "access_denied"}
            model_confirm, error = await control.invoke(owner, "order_confirm", {
                "draft_id": did, "revision": 1, "content_hash": winner["content_hash"],
                "confirmed": True,
            })
            assert error and model_confirm == {"error": "console_confirmation_required"}
            model_write, error = await control.invoke(owner, "order_mark_written", {
                "draft_id": did, "revision": 1, "content_hash": winner["content_hash"],
                "order_no": "SO-SYNTH", "verification": "oit_readback", "record_id": "r1",
            })
            assert error and model_write == {"error": "console_verification_required"}

            confirmed, error = control.console_confirm(owner, {
                "draft_id": did, "revision": 1, "content_hash": winner["content_hash"],
                "confirmed": True,
            })
            assert not error and confirmed["status"] == "approved"
            assert control.console_confirm(other, {
                "draft_id": did, "revision": 1, "content_hash": winner["content_hash"],
                "confirmed": True,
            })[1]

            # 写入结果不明后，另一实例和本人模型桥都不能重放确认或自动补录。
            unknown, error = await control.invoke(owner, "order_mark_unknown", {"draft_id": did})
            assert not error and unknown["status"] == "unknown"
            replay, _ = await control.invoke("clerk-b", "order_create", args)
            assert replay == {"status": "duplicate"}
            assert control.console_confirm(owner, {
                "draft_id": did, "revision": 1, "content_hash": winner["content_hash"],
                "confirmed": True,
            })[1]
            resolved, error = control.console_mark_written(owner, {
                "draft_id": did, "revision": 1, "content_hash": winner["content_hash"],
                "order_no": "SO-SYNTH", "verification": "manual_verified", "record_id": "r1",
            })
            assert not error and resolved["status"] == "done"
            print("ORDER HUB CENTRAL DEDUP: PASS")
        finally:
            control.close()


if __name__ == "__main__":
    asyncio.run(main())
