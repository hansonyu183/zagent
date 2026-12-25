"""quote 插件离线单元回归（#215，合成数据，无真实企微/OIT）。

运行：PYTHONUTF8=1 python -B plugins/quote/tests/unit_quote.py
覆盖：群客户映射、中心去重、版本哈希确认、修改后重审、待定价禁确认、状态机与创建者隔离。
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
            check("create_pending_with_revision_hash",
                  r1["status"] == "pending" and r1["draft_id"]
                  and r1["revision"] == 1 and len(r1["content_hash"]) == 64)
            dup = store.create("u2", "R1", "C1", "m1", ITEMS, "", "别的文本", "2026-12-24")
            check("create_duplicate_no_content", dup == {"status": "duplicate"})

            # 待定价：即使版本匹配也禁止确认
            r2 = store.create("u1", "R1", "C1", "m2", NO_PRICE, "", "待人工定价", "2026-12-24")
            check("create_needs_pricing", r2["status"] == "needs_pricing")
            check("confirm_needs_pricing_blocked",
                  store.confirm("u1", r2["draft_id"], r2["revision"], r2["content_hash"])
                  == {"error": "pricing_required"})

            # 审价必须绑定当前版本和内容；状态非法跳转被拒绝
            did = r1["draft_id"]
            check("mark_sent_before_approve_denied", store.mark_sent("u1", did) is None)
            check("confirm_wrong_revision_denied",
                  store.confirm("u1", did, 2, r1["content_hash"])
                  == {"error": "confirmation_stale"})
            check("confirm_wrong_hash_denied",
                  store.confirm("u1", did, 1, "0" * 64)
                  == {"error": "confirmation_stale"})
            conf = store.confirm("u1", did, r1["revision"], r1["content_hash"])
            check("confirm_returns_send_payload",
                  conf is not None and conf.get("status") == "approved"
                  and conf.get("roomid") == "R1" and conf.get("source_msgid") == "m1"
                  and conf.get("text") == "商品A 10 元/桶"
                  and conf.get("confirmed_by") == "u1" and conf.get("revision") == 1)
            check("confirm_twice_denied",
                  store.confirm("u1", did, r1["revision"], r1["content_hash"]) is None)
            check("update_approved_denied",
                  store.update("u1", did, "改", ITEMS, "", "2026-12-24") is None)
            check("mark_sent_ok", store.mark_sent("u1", did) == {"status": "sent", "draft_id": did})

            # 驳回 → 修改 → 重新待审 → 确认
            r3 = store.create("u1", "R1", "C1", "m3", ITEMS, "", "文本3", "2026-12-24")
            d3 = r3["draft_id"]
            check("reject_pending", store.reject("u1", d3)["status"] == "rejected")
            rejected = store.get("u1", d3)
            check("confirm_rejected_denied",
                  store.confirm("u1", d3, rejected["revision"], rejected["content_hash"]) is None)
            upd = store.update("u1", d3, "改后文本3", NO_PRICE, "", "2026-12-25")
            check("update_rejected_back_to_needs_pricing",
                  upd is not None and upd["status"] == "needs_pricing"
                  and upd["revision"] == rejected["revision"] + 1)
            upd2 = store.update("u1", d3, "改后文本3", ITEMS, "oit:/price", "2026-12-25")
            check("update_with_price_back_to_pending",
                  upd2["status"] == "pending" and upd2["revision"] == rejected["revision"] + 2
                  and upd2["content_hash"] != rejected["content_hash"])
            check("old_confirmation_invalid_after_update",
                  store.confirm("u1", d3, rejected["revision"], rejected["content_hash"])
                  == {"error": "confirmation_stale"})
            check("confirm_after_update_ok",
                  store.confirm("u1", d3, upd2["revision"], upd2["content_hash"])["status"]
                  == "approved")

            # 创建者隔离：他人 get/update/confirm/list 均不可见
            check("isolation_get_denied", store.get("u2", did) is None)
            check("isolation_get_unknown_same", store.get("u2", "no-such") is None)
            check("isolation_update_denied",
                  store.update("u2", did, "篡改", ITEMS, "", "2026-12-24") is None)
            current_d3 = store.get("u1", d3)
            check("isolation_confirm_denied",
                  store.confirm("u2", d3, current_d3["revision"], current_d3["content_hash"])
                  is None)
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
                  and detail["status"] == "sent" and detail["revision"] == 1
                  and detail["content_hash"] == r1["content_hash"])

            # 中心库的独立连接也遵守同一消息唯一约束，且不泄露他人草稿。
            peer = Store(str(Path(td) / "quote.db"))
            try:
                check("central_cross_connection_dedup",
                      peer.create("u2", "R1", "C1", "m1", ITEMS, "", "另一实例", "2026-12-24")
                      == {"status": "duplicate"})
                check("central_cross_connection_owner_isolation", peer.get("u2", did) is None)
            finally:
                peer.close()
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
