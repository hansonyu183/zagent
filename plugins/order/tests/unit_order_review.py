"""#221 审查修复：版本化本人确认与可信写单核实（合成数据）。"""
from __future__ import annotations

import sys
import tempfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from order_core.store import Store  # noqa: E402

ITEMS = [{"product_id": "P1", "product": "合成商品", "unit": "桶",
          "quantity": 1, "unit_price": "10.000000"}]


def confirm_current(store, uid, draft_id):
    draft = store.get(uid, draft_id)
    return store.confirm(uid, draft_id, draft["revision"], draft["content_hash"])


def mark_readback(store, uid, draft_id, order_no="SO-SYNTH-1"):
    draft = store.get(uid, draft_id)
    return store.mark_written(
        uid, draft_id, order_no, draft["revision"], draft["content_hash"],
        "oit_readback", "oit-record-synth-1",
    )


def main():
    with tempfile.TemporaryDirectory(prefix="order-review-") as tmp:
        store = Store(str(Path(tmp) / "order.db"))
        try:
            created = store.create("clerk-a", "room-a", "msg-a", "cust-a", ITEMS, "oit:synth", "")
            assert created["revision"] == 1 and len(created["content_hash"]) == 64
            did = created["draft_id"]

            assert store.confirm("clerk-a", did, 2, created["content_hash"]) == {
                "error": "confirmation_stale",
            }
            confirmed = confirm_current(store, "clerk-a", did)
            assert confirmed["status"] == "approved"
            assert confirmed["confirmed_by"] == "clerk-a"
            assert confirmed["revision"] == 1

            stale_write = store.mark_written(
                "clerk-a", did, "SO-STALE", 2, created["content_hash"],
                "oit_readback", "oit-record-synth-1",
            )
            assert stale_write == {"error": "confirmation_stale"}
            wrong_evidence = store.mark_written(
                "clerk-a", did, "SO-WRONG", 1, created["content_hash"],
                "manual_verified", "oit-record-synth-1",
            )
            assert wrong_evidence == {"error": "oit_readback_required"}
            written = mark_readback(store, "clerk-a", did)
            assert written["status"] == "done" and written["verified_by"] == "clerk-a"
            assert written["verification"] == "oit_readback"
            detail = store.get("clerk-a", did)
            assert detail["order_no"] == "SO-SYNTH-1"
            assert detail["written_revision"] == 1
            assert detail["written_content_hash"] == created["content_hash"]

            changed = store.create("clerk-a", "room-a", "msg-b", "cust-a", ITEMS, "", "old")
            first = store.get("clerk-a", changed["draft_id"])
            updated = store.update(
                "clerk-a", changed["draft_id"], "cust-a", ITEMS, "oit:new", "new",
            )
            assert updated["revision"] == first["revision"] + 1
            assert updated["content_hash"] != first["content_hash"]
            assert store.confirm(
                "clerk-a", changed["draft_id"], first["revision"], first["content_hash"],
            ) == {"error": "confirmation_stale"}
            assert confirm_current(store, "clerk-a", changed["draft_id"])["status"] == "approved"
            assert store.mark_unknown("clerk-a", changed["draft_id"])["status"] == "unknown"
            current = store.get("clerk-a", changed["draft_id"])
            assert store.mark_written(
                "clerk-a", changed["draft_id"], "SO-UNKNOWN", current["revision"],
                current["content_hash"], "oit_readback", "oit-record-synth-2",
            ) == {"error": "manual_verification_required"}
            resolved = store.mark_written(
                "clerk-a", changed["draft_id"], "SO-UNKNOWN", current["revision"],
                current["content_hash"], "manual_verified", "oit-record-synth-2",
            )
            assert resolved["status"] == "done" and resolved["verification"] == "manual_verified"

            peer = Store(str(Path(tmp) / "order.db"))
            try:
                assert peer.create("clerk-b", "room-a", "msg-a", "cust-b", ITEMS, "", "") == {
                    "status": "duplicate",
                }
                assert peer.get("clerk-b", did) is None
            finally:
                peer.close()
        finally:
            store.close()
    print("ORDER REVIEWED WRITE STATE: PASS")


if __name__ == "__main__":
    main()
