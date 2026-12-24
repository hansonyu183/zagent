"""quote 插件离线单元回归（#215，合成数据，无真实企微/OIT）。

运行：PYTHONUTF8=1 python -B plugins/quote/tests/unit_quote.py
覆盖：群客户映射解析、草稿去重、待定价禁止确认、审价/驳回/修改/标记发送状态机、创建者隔离。
"""
from __future__ import annotations

import sys
import tempfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from quote_core.config import parse_settings  # noqa: E402
from quote_core.store import Store  # noqa: E402

CHECKS: list[tuple[str, bool]] = []


def check(name: str, ok: bool) -> None:
    CHECKS.append((name, bool(ok)))
    print(f"{'PASS' if ok else 'FAIL'} {name}")


ITEMS = [{"product": "商品A", "unit": "桶", "unit_price": 10.0, "quantity": 3, "amount": 30.0}]
NO_PRICE = [{"product": "商品A", "unit": "桶", "unit_price": None}]


def main() -> int:
    s = parse_settings({"room_customers": [
        {"roomid": "R1", "customer_id": "C1"},
        {"roomid": "R1", "customer_id": "C_DUP"},
        {"roomid": "R2"},
        {"roomid": "", "customer_id": "C2"},
        "not-a-dict",
    ]})
    check("config_mapping_first_valid_only",
          s.customer_for_room("R1") == "C1" and s.customer_for_room("R2") is None
          and s.customer_for_room("R9") is None)
    check("config_empty_settings", parse_settings({}).room_customers == ()
          and parse_settings(None).room_customers == ())

    with tempfile.TemporaryDirectory(prefix="quote-unit-") as td:
        store = Store(str(Path(td) / "quote.db"))
        try:
            # 建草稿 + 同消息去重（不泄露既有内容）
            r1 = store.create("u1", "R1", "C1", "m1", ITEMS, "oit:/price 2026-12-24",
                              "商品A 10 元/桶", "2026-12-24")
            check("create_pending", r1["status"] == "pending" and r1["draft_id"])
            dup = store.create("u2", "R1", "C1", "m1", ITEMS, "", "别的文本", "2026-12-24")
            check("create_duplicate_no_content", dup == {"status": "duplicate"})

            # 待定价：禁止确认
            r2 = store.create("u1", "R1", "C1", "m2", NO_PRICE, "", "待人工定价", "2026-12-24")
            check("create_needs_pricing", r2["status"] == "needs_pricing")
            check("confirm_needs_pricing_blocked",
                  store.confirm("u1", r2["draft_id"]) == {"error": "pricing_required"})

            # 审价 → 标记发送；状态非法跳转被拒绝
            did = r1["draft_id"]
            check("mark_sent_before_approve_denied", store.mark_sent("u1", did) is None)
            conf = store.confirm("u1", did)
            check("confirm_returns_send_payload",
                  conf is not None and conf.get("status") == "approved"
                  and conf.get("roomid") == "R1" and conf.get("source_msgid") == "m1"
                  and conf.get("text") == "商品A 10 元/桶")
            check("confirm_twice_denied", store.confirm("u1", did) is None)
            check("update_approved_denied",
                  store.update("u1", did, "改", ITEMS, "", "2026-12-24") is None)
            check("mark_sent_ok", store.mark_sent("u1", did) == {"status": "sent", "draft_id": did})

            # 驳回 → 修改 → 重新待审 → 确认
            r3 = store.create("u1", "R1", "C1", "m3", ITEMS, "", "文本3", "2026-12-24")
            d3 = r3["draft_id"]
            check("reject_pending", store.reject("u1", d3)["status"] == "rejected")
            check("confirm_rejected_denied", store.confirm("u1", d3) is None)
            upd = store.update("u1", d3, "改后文本3", NO_PRICE, "", "2026-12-25")
            check("update_rejected_back_to_needs_pricing",
                  upd is not None and upd["status"] == "needs_pricing")
            upd2 = store.update("u1", d3, "改后文本3", ITEMS, "oit:/price", "2026-12-25")
            check("update_with_price_back_to_pending", upd2["status"] == "pending")
            check("confirm_after_update_ok", store.confirm("u1", d3)["status"] == "approved")

            # 创建者隔离：他人 get/update/confirm/list 均不可见
            check("isolation_get_denied", store.get("u2", did) is None)
            check("isolation_get_unknown_same", store.get("u2", "no-such") is None)
            check("isolation_update_denied",
                  store.update("u2", did, "篡改", ITEMS, "", "2026-12-24") is None)
            check("isolation_confirm_denied", store.confirm("u2", d3) is None)
            mine = store.list("u1")
            check("isolation_list_owner_only",
                  len(mine) == 3 and all(d["id"] for d in mine)
                  and store.list("u2") == [])
            pendings = store.list("u1", "pending")
            check("list_status_filter", all(d["status"] == "pending" for d in pendings))
            detail = store.get("u1", did)
            check("get_detail_fields",
                  detail["items"][0]["product"] == "商品A"
                  and detail["price_basis"] == "oit:/price 2026-12-24"
                  and detail["status"] == "sent")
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
