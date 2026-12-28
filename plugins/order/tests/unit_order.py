"""order 插件离线单元回归（#218，合成数据）。

运行：PYTHONUTF8=1 python -B plugins/order/tests/unit_order.py
覆盖：去重、待定价禁确认、确认载荷、unknown 禁止重放与人工补录、驳回修改、创建者隔离。
"""
from __future__ import annotations

import sys
import tempfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from order_core.store import Store  # noqa: E402

CHECKS: list[tuple[str, bool]] = []


def check(name: str, ok: bool) -> None:
    CHECKS.append((name, bool(ok)))
    print(f"{'PASS' if ok else 'FAIL'} {name}")


ITEMS = [{"product_id": "P1", "product": "商品A", "unit": "桶",
          "quantity": 3, "unit_price": 10.0, "amount": 30.0}]
NO_PRICE = [{"product_id": "P1", "product": "商品A", "unit": "桶",
             "quantity": 3, "unit_price": None}]
QUOTE_ITEMS = [{"product_id": "P-RAW", "product": "商品RAW", "spec": "SPEC-RAW",
                "unit_price": "12.3400", "buckets": 3}]


def confirm_current(store, uid, draft_id):
    draft = store.get(uid, draft_id)
    return store.confirm(uid, draft_id, draft["revision"], draft["content_hash"])


def write_current(store, uid, draft_id, order_no, verification="oit_readback"):
    draft = store.get(uid, draft_id)
    return store.mark_written(
        uid, draft_id, order_no, draft["revision"], draft["content_hash"],
        verification, "oit-record-synth",
    )


def main() -> int:
    with tempfile.TemporaryDirectory(prefix="order-unit-") as td:
        store = Store(str(Path(td) / "order.db"))
        try:
            r1 = store.create("u1", "R1", "m1", "C1", ITEMS, "oit:/price", "原文摘要")
            check("create_pending", r1["status"] == "pending" and r1["draft_id"])
            check("create_duplicate_no_content",
                  store.create("u2", "R1", "m1", "C2", ITEMS, "", "") == {"status": "duplicate"})

            did = r1["draft_id"]
            conf = confirm_current(store, "u1", did)
            check("confirm_returns_write_payload",
                  conf["status"] == "approved" and conf["customer_id"] == "C1"
                  and conf["items"][0]["product_id"] == "P1"
                  and conf["items"][0]["quantity"] == 3 and conf["roomid"] == "R1")
            check("confirm_twice_denied", confirm_current(store, "u1", did) is None)

            # 写入结果不明：approved → unknown → 人工核实补录单号；不可直接再确认
            check("mark_unknown", store.mark_unknown("u1", did)["status"] == "unknown")
            check("unknown_cannot_confirm", confirm_current(store, "u1", did) is None)
            check("unknown_cannot_update",
                  store.update("u1", did, "C1", ITEMS, "", "") is None)
            w = write_current(store, "u1", did, "SO-001", "manual_verified")
            check("unknown_manual_resolve_done",
                  w["status"] == "done" and w["order_no"] == "SO-001")
            check("done_cannot_mark_unknown", store.mark_unknown("u1", did) is None)
            detail = store.get("u1", did)
            check("done_detail_order_no", detail["status"] == "done"
                  and detail["order_no"] == "SO-001")

            # 待定价：禁止确认；补价后可确认并直接写单
            r2 = store.create("u1", "R1", "m2", "C1", NO_PRICE, "", "")
            d2 = r2["draft_id"]
            check("needs_pricing", r2["status"] == "needs_pricing")
            check("confirm_needs_pricing_blocked",
                  confirm_current(store, "u1", d2) == {"error": "pricing_required"})
            check("reject_then_update",
                  store.reject("u1", d2)["status"] == "rejected"
                  and store.update("u1", d2, "C1", ITEMS, "oit:/price", "")["status"] == "pending")
            check("confirm_after_update", confirm_current(store, "u1", d2)["status"] == "approved")
            check("mark_written_from_approved",
                  write_current(store, "u1", d2, "SO-002")["status"] == "done")

            # 单商品按报价开单：原始 spec / unitPriceYuan / buckets 直接进入 OIT values
            r3 = store.create("u1", "R1", "m3-quote", "C-RAW", QUOTE_ITEMS,
                              "oit:/eba/v_bb/quote@synth", "合成报单")
            conf3 = confirm_current(store, "u1", r3["draft_id"])
            check("quote_form_confirm_preserves_raw_oit_values", conf3.get("oit_values") == {
                "customerId": "C-RAW", "productId": "P-RAW", "spec": "SPEC-RAW",
                "unitPriceYuan": "12.3400", "buckets": 3,
            })
            mark_conflict = getattr(store, "mark_quote_conflict", None)
            conflict = mark_conflict("u1", r3["draft_id"]) if mark_conflict else None
            check("quote_conflict_requires_new_price",
                  conflict is not None and conflict["status"] == "needs_pricing")
            check("quote_conflict_cannot_replay_approved_write",
                  confirm_current(store, "u1", r3["draft_id"]) == {"error": "pricing_required"})
            fresh_items = [dict(QUOTE_ITEMS[0], unit_price="12.3500")]
            store.update("u1", r3["draft_id"], "C-RAW", fresh_items,
                         "oit:/eba/v_bb/quote@synth-fresh", "重新询价")
            conf3_fresh = confirm_current(store, "u1", r3["draft_id"])
            check("quote_conflict_fresh_price_requires_and_gets_new_confirmation",
                  conf3_fresh is not None
                  and conf3_fresh["oit_values"]["unitPriceYuan"] == "12.3500")

            # 创建者隔离
            check("isolation_get", store.get("u2", did) is None)
            current_d2 = store.get("u1", d2)
            check("isolation_confirm", store.confirm(
                "u2", d2, current_d2["revision"], current_d2["content_hash"]) is None)
            check("isolation_mark_unknown", store.mark_unknown("u2", did) is None)
            check("isolation_mark_written", store.mark_written(
                "u2", did, "SO-X", detail["revision"], detail["content_hash"],
                "manual_verified", "oit-record-synth") is None)
            check("isolation_list", store.list("u2") == [] and len(store.list("u1")) == 3)
            check("list_status_filter",
                  len(store.list("u1", "done")) == 2 and store.list("u1", "pending") == [])
        finally:
            store.close()

    failed = [n for n, ok in CHECKS if not ok]
    print(f"\ntotal={len(CHECKS)} passed={len(CHECKS) - len(failed)} failed={len(failed)}")
    if failed:
        print("FAILED:", ", ".join(failed))
        return 1
    print("result: PASS")
    return 0


if __name__ == "__main__":
    sys.exit(main())
