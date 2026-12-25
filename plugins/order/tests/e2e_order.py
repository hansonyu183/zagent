"""order 插件宿主端到端（#218）：真实 PluginTestHost + 发布 zip + 独立 mode=ro 回读。

合成数据，无真实企微/OIT。验证安装、九工具公开入口、明细硬校验、去重、状态机、
报价冲突重新确认、unknown 禁止重放与人工补录、身份隔离。

运行（QwenPaw Desktop 自带 Python 3.11）：
  PYTHONUTF8=1 "$PY" -B plugins/order/tests/e2e_order.py
"""
from __future__ import annotations

import asyncio
import importlib.util
import json
import os
import shutil
import sqlite3
import sys
import tempfile
import time
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
PLUGIN_DIR = HERE.parent

try:
    import qwenpaw  # noqa: F401
except ImportError:
    import site

    for cand in (
        os.environ.get("QWENPAW_SITE", ""),
        r"D:/Program Files/QwenPaw Desktop/binaries/channel-runtime/site",
    ):
        if cand and Path(cand).is_dir():
            site.addsitedir(cand)
            break

from qwenpaw.plugins.archive import find_plugin_root, safe_extract_zip  # noqa: E402
from qwenpaw.plugins.testing import PluginTestHost  # noqa: E402

DENIED = '{"error": "access_denied"}'
VERSION = "0.2.0"
ROOM = "room-synth-sales"
U1, U2 = "clerk-synth-1", "clerk-synth-2"
ITEMS = [{"product_id": "P1", "product": "商品A", "unit": "桶",
          "quantity": 3, "unit_price": 10.0, "amount": 30.0}]
QUOTE_ITEMS = [{"product_id": "P-RAW", "product": "商品RAW", "spec": "SPEC-RAW",
                "unit_price": "12.3400", "buckets": 3}]


def build_zip() -> Path:
    spec = importlib.util.spec_from_file_location("order_build", PLUGIN_DIR / "build.py")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod.build()


def text_of(res) -> str:
    return "".join(getattr(b, "text", None) or "" for b in res.content)


def data_of(res) -> dict:
    return json.loads(text_of(res))


def ro_count(db_path: Path) -> int:
    conn = sqlite3.connect(f"file:{db_path.as_posix()}?mode=ro", uri=True, timeout=10)
    try:
        conn.execute("PRAGMA query_only = ON")
        return conn.execute("SELECT COUNT(*) FROM drafts").fetchone()[0]
    finally:
        conn.close()


async def run() -> dict:
    t0 = time.monotonic()
    checks: dict[str, bool] = {}
    zip_path = build_zip()
    tmp = tempfile.mkdtemp(prefix="order-e2e-")
    try:
        root = Path(tmp)
        stage = root / "extract"
        stage.mkdir()
        with zipfile.ZipFile(zip_path) as zf:
            safe_extract_zip(zf, stage)
        plugin_dir = find_plugin_root(stage)

        async with PluginTestHost(root) as host:
            res = await host.install(plugin_dir, config={})
            assert res.ok and res.version == VERSION, "install failed"
            db_path = root / "plugin-data" / "order" / "order.db"

            async def call(name, args, uid):
                return await host.call_tool(name, args, user_id=uid)

            # 明细硬校验：缺 product_id / 数量非正数 / 缺单位 均拒绝且不落库
            for bad in (
                [{"product": "商品A", "unit": "桶", "quantity": 3}],
                [{"product_id": "P1", "product": "商品A", "unit": "桶", "quantity": 0}],
                [{"product_id": "P1", "product": "商品A", "unit": "桶", "quantity": -2}],
                [{"product_id": "P1", "product": "商品A", "quantity": 3}],
                [dict(QUOTE_ITEMS[0], buckets=0)],
                [dict(QUOTE_ITEMS[0], buckets=251)],
                [dict(QUOTE_ITEMS[0], buckets=True)],
                [dict(QUOTE_ITEMS[0], unit_price=12.34)],
                QUOTE_ITEMS + QUOTE_ITEMS,
                [],
            ):
                r = await call("order_create", {
                    "roomid": ROOM, "source_msgid": "bad", "customer_id": "C1",
                    "items": bad}, U1)
                assert r.is_error and data_of(r)["error"] == "items_invalid", bad
            assert ro_count(db_path) == 0
            checks["items_hard_validation"] = True

            # 正常建草稿 + 去重
            args1 = {"roomid": ROOM, "source_msgid": "m1", "customer_id": "C1",
                     "items": ITEMS, "price_basis": "oit:/price@synth", "note": "合成报单"}
            r = await call("order_create", args1, U1)
            d1 = data_of(r)
            assert not r.is_error and d1["status"] == "pending"
            did = d1["draft_id"]
            r = await call("order_create", args1, U1)
            assert data_of(r) == {"status": "duplicate"}
            assert ro_count(db_path) == 1
            checks["create_and_dedup"] = True

            # 身份与他人隔离
            for name, args, uid in (
                ("order_get", {"draft_id": did}, ""),
                ("order_get", {"draft_id": did}, U2),
                ("order_confirm", {"draft_id": did}, U2),
                ("order_mark_unknown", {"draft_id": did}, U2),
            ):
                r = await call(name, args, uid)
                assert r.is_error and text_of(r) == DENIED, (name, uid)
            r = await call("order_list", {}, U2)
            assert data_of(r)["drafts"] == []
            checks["identity_and_owner_isolation"] = True

            # 确认载荷 → unknown（禁止重放）→ 人工补录单号
            r = await call("order_confirm", {"draft_id": did}, U1)
            conf = data_of(r)
            assert conf["status"] == "approved" and conf["customer_id"] == "C1" \
                and conf["items"][0]["product_id"] == "P1" and conf["items"][0]["quantity"] == 3
            r = await call("order_mark_unknown", {"draft_id": did}, U1)
            assert data_of(r)["status"] == "unknown"
            r = await call("order_confirm", {"draft_id": did}, U1)
            assert r.is_error and text_of(r) == DENIED  # unknown 不可再确认（禁止重放）
            r = await call("order_mark_written", {"draft_id": did, "order_no": "SO-001"}, U1)
            assert data_of(r)["status"] == "done"
            checks["confirm_unknown_manual_resolve"] = True

            # 待定价禁确认 → 驳回 → 修改补价 → 确认 → 写单
            r = await call("order_create", {
                "roomid": ROOM, "source_msgid": "m2", "customer_id": "C1",
                "items": [{"product_id": "P2", "product": "商品B", "unit": "件",
                           "quantity": 5, "unit_price": None}]}, U1)
            d2 = data_of(r)
            assert d2["status"] == "needs_pricing"
            r = await call("order_confirm", {"draft_id": d2["draft_id"]}, U1)
            assert r.is_error and data_of(r)["error"] == "pricing_required"
            r = await call("order_reject", {"draft_id": d2["draft_id"]}, U1)
            assert data_of(r)["status"] == "rejected"
            r = await call("order_update", {
                "draft_id": d2["draft_id"], "customer_id": "C1", "items": ITEMS,
                "price_basis": "oit:/price@synth"}, U1)
            assert data_of(r)["status"] == "pending"
            r = await call("order_confirm", {"draft_id": d2["draft_id"]}, U1)
            assert data_of(r)["status"] == "approved"
            r = await call("order_mark_written", {"draft_id": d2["draft_id"],
                                                  "order_no": "SO-002"}, U1)
            assert data_of(r)["status"] == "done"
            checks["pricing_reject_update_write_flow"] = True

            # 单商品按报价开单：数量不是必填桶数，原始价格字符串不得舍入
            r = await call("order_create", {
                "roomid": ROOM, "source_msgid": "m3-quote", "customer_id": "C-RAW",
                "items": QUOTE_ITEMS, "price_basis": "oit:/eba/v_bb/quote@synth"}, U1)
            d3 = data_of(r)
            assert not r.is_error and d3["status"] == "pending"
            r = await call("order_confirm", {"draft_id": d3["draft_id"]}, U1)
            conf3 = data_of(r)
            assert conf3["oit_values"] == {
                "customerId": "C-RAW", "productId": "P-RAW", "spec": "SPEC-RAW",
                "unitPriceYuan": "12.3400", "buckets": 3,
            }
            checks["quote_form_preserves_raw_oit_values"] = True

            # 价格/规格冲突：作废旧确认，重新询价并再次人工确认，禁止重放旧载荷
            r = await call("order_mark_quote_conflict", {"draft_id": d3["draft_id"]}, U1)
            assert data_of(r)["status"] == "needs_pricing"
            r = await call("order_confirm", {"draft_id": d3["draft_id"]}, U1)
            assert r.is_error and data_of(r)["error"] == "pricing_required"
            fresh_items = [dict(QUOTE_ITEMS[0], unit_price="12.3500")]
            r = await call("order_update", {
                "draft_id": d3["draft_id"], "customer_id": "C-RAW", "items": fresh_items,
                "price_basis": "oit:/eba/v_bb/quote@synth-fresh"}, U1)
            assert data_of(r)["status"] == "pending"
            r = await call("order_confirm", {"draft_id": d3["draft_id"]}, U1)
            conf3_fresh = data_of(r)
            assert conf3_fresh["oit_values"]["unitPriceYuan"] == "12.3500"
            checks["quote_conflict_requires_requote_and_confirmation"] = True

            # 列表筛选与详情
            r = await call("order_list", {"status": "done"}, U1)
            assert len(data_of(r)["drafts"]) == 2
            r = await call("order_get", {"draft_id": did}, U1)
            assert data_of(r)["draft"]["order_no"] == "SO-001"
            checks["list_filter_and_detail"] = True

            return {"overall": "PASS" if all(checks.values()) else "FAILED",
                    "plugin_version": VERSION, "checks": checks,
                    "elapsed_seconds": round(time.monotonic() - t0, 2)}
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


def main() -> int:
    ev_path = PLUGIN_DIR / "dist" / "e2e-order-evidence.json"
    ev_path.parent.mkdir(parents=True, exist_ok=True)
    try:
        ev = asyncio.run(run())
    except AssertionError as exc:
        ev = {"overall": "FAILED", "error_code": str(exc)[:100] or "assertion_failed"}
    except Exception as exc:
        ev = {"overall": "FAILED", "error_code": type(exc).__name__}
    ev_path.write_text(json.dumps(ev, ensure_ascii=False, indent=2), encoding="utf-8")
    print(json.dumps(ev, ensure_ascii=False, indent=2))
    return 0 if ev.get("overall") == "PASS" else 2


if __name__ == "__main__":
    sys.exit(main())
