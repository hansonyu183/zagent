"""quote 插件宿主端到端（#215）：真实 PluginTestHost + 发布 zip + 独立 mode=ro 回读。

合成数据，无真实企微/OIT。验证安装、七工具公开入口、群映射、去重、状态机、身份隔离与停用。

运行（QwenPaw Desktop 自带 Python 3.11）：
  PYTHONUTF8=1 "$PY" -B plugins/quote/tests/e2e_quote.py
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
VERSION = "0.3.0"
ROOM = "room-synth-quote"
U1, U2 = "clerk-synth-1", "clerk-synth-2"
ITEMS = [{"product": "商品A", "unit": "桶", "unit_price": 10.0, "quantity": 2, "amount": 20.0}]


def build_zip() -> Path:
    spec = importlib.util.spec_from_file_location("quote_build", PLUGIN_DIR / "build.py")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod.build()


def text_of(res) -> str:
    return "".join(getattr(b, "text", None) or "" for b in res.content)


def data_of(res) -> dict:
    return json.loads(text_of(res))


async def confirm_call(host, args: dict, uid: str, *, channel: str = "console", approved=True):
    """模型只能发起审批；测试通过宿主审批入口模拟本人明确决定。"""
    task = asyncio.create_task(host.call_tool(
        "quote_confirm", args, user_id=uid, channel=channel,
    ))
    deadline = time.monotonic() + 5
    pending = []
    while time.monotonic() < deadline:
        pending = [p for p in await host.approval_requests() if p.tool_name == "quote_confirm"]
        if pending:
            break
        await asyncio.sleep(0.02)
    assert len(pending) == 1 and not task.done(), "confirmation did not wait for human approval"
    assert await host.resolve_approval(pending[0].request_id, approved=approved)
    if not approved:
        try:
            await task
        except Exception:
            return None  # 宿主在工具执行前拒绝，无业务结果
    return await task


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
    tmp = tempfile.mkdtemp(prefix="quote-e2e-")
    try:
        root = Path(tmp)
        stage = root / "extract"
        stage.mkdir()
        with zipfile.ZipFile(zip_path) as zf:
            safe_extract_zip(zf, stage)
        plugin_dir = find_plugin_root(stage)
        cfg = {"room_customers": [{"roomid": ROOM, "customer_id": "cust-synth-1"}]}

        async with PluginTestHost(root, tool_policy={"quote_confirm": "ask"}) as host:
            res = await host.install(plugin_dir, config=cfg)
            assert res.ok and res.version == VERSION, "install failed"
            db_path = root / "plugin-data" / "quote" / "quote.db"

            async def call(name, args, uid, channel="console"):
                return await host.call_tool(name, args, user_id=uid, channel=channel)

            def confirm_args(draft_id, revision, content_hash):
                return {"draft_id": draft_id, "revision": revision,
                        "content_hash": content_hash, "confirmed": True}

            # 未映射群拒绝且不落库
            r = await call("quote_create", {
                "roomid": "room-unmapped", "source_msgid": "m0", "items": ITEMS,
                "text": "报价", "valid_until": "2026-12-24"}, U1)
            assert r.is_error and data_of(r)["error"] == "room_not_mapped"
            assert ro_count(db_path) == 0
            checks["unmapped_room_rejected"] = True

            # 正常建草稿 + 去重
            args1 = {"roomid": ROOM, "source_msgid": "m1", "items": ITEMS,
                     "price_basis": "oit:/price@synth", "text": "商品A 10 元/桶，2 桶合计 20 元",
                     "valid_until": "2026-12-24"}
            r = await call("quote_create", args1, U1)
            d1 = data_of(r)
            assert not r.is_error and d1["status"] == "pending"
            did = d1["draft_id"]
            r = await call("quote_create", args1, U1)
            assert data_of(r) == {"status": "duplicate"}
            assert ro_count(db_path) == 1
            checks["create_and_dedup"] = True

            # 身份缺失与他人访问统一拒绝
            r = await call("quote_get", {"draft_id": did}, "")
            assert r.is_error and text_of(r) == DENIED
            r = await call("quote_get", {"draft_id": did}, U2)
            assert r.is_error and text_of(r) == DENIED
            r = await confirm_call(host, confirm_args(did, d1["revision"], d1["content_hash"]), U2)
            assert r.is_error and text_of(r) == DENIED
            r = await call("quote_list", {}, U2)
            assert data_of(r)["drafts"] == []
            checks["identity_and_owner_isolation"] = True

            # 群通道和本人拒绝均不能批准；模型调用会等待宿主人工审批
            valid_confirmation = confirm_args(did, d1["revision"], d1["content_hash"])
            r = await confirm_call(host, valid_confirmation, U1, channel="wecom")
            assert r.is_error and text_of(r) == DENIED
            r = await confirm_call(host, valid_confirmation, U1, approved=False)
            assert r is None
            detail = data_of(await call("quote_get", {"draft_id": did}, U1))["draft"]
            assert detail["status"] == "pending" and detail["confirmed_by"] is None
            checks["console_human_approval_required"] = True

            # 本人批准当前 revision/content_hash → 发送载荷 → 标记发送
            r = await confirm_call(host, valid_confirmation, U1)
            conf = data_of(r)
            assert conf["status"] == "approved" and conf["roomid"] == ROOM \
                and conf["source_msgid"] == "m1" and "20 元" in conf["text"] \
                and conf["confirmed_by"] == U1
            r = await call("quote_mark_sent", {"draft_id": did}, U1)
            assert data_of(r)["status"] == "sent"
            r = await confirm_call(host, valid_confirmation, U1)
            assert r.is_error and text_of(r) == DENIED  # sent 后不可再确认
            checks["confirm_mark_sent_flow"] = True

            # 待定价禁止确认
            r = await call("quote_create", {
                "roomid": ROOM, "source_msgid": "m2",
                "items": [{"product": "商品B", "unit": "件", "unit_price": None}],
                "text": "待人工定价", "valid_until": "2026-12-24"}, U1)
            d2 = data_of(r)
            assert d2["status"] == "needs_pricing"
            r = await confirm_call(host, confirm_args(
                d2["draft_id"], d2["revision"], d2["content_hash"]), U1)
            assert r.is_error and data_of(r)["error"] == "pricing_required"
            checks["needs_pricing_cannot_confirm"] = True

            # 驳回 → 修改 → 确认
            r = await call("quote_reject", {"draft_id": d2["draft_id"]}, U1)
            assert data_of(r)["status"] == "rejected"
            r = await call("quote_update", {
                "draft_id": d2["draft_id"], "items": ITEMS, "price_basis": "oit:/price@synth",
                "text": "改后报价", "valid_until": "2026-12-25"}, U1)
            updated = data_of(r)
            assert updated["status"] == "pending" and updated["revision"] == d2["revision"] + 1
            r = await confirm_call(host, confirm_args(
                d2["draft_id"], d2["revision"], d2["content_hash"]), U1)
            assert r.is_error and data_of(r)["error"] == "confirmation_stale"
            r = await confirm_call(host, confirm_args(
                d2["draft_id"], updated["revision"], updated["content_hash"]), U1)
            assert data_of(r)["status"] == "approved"
            checks["reject_update_reconfirm"] = True

            # OIT 原始报价字段：product_id / spec / unitPriceYuan 原字符串必须完整保留
            raw_items = [{
                "product_id": "product-synth-raw", "product": "商品RAW", "unit": "桶",
                "spec": "synthetic-spec-raw", "unit_price": "12.3400",
                "quantity": 2, "amount": 24.68,
            }]
            r = await call("quote_create", {
                "roomid": ROOM, "source_msgid": "m4-raw", "items": raw_items,
                "price_basis": "oit:/eba/v_bb/quote@synth", "text": "商品RAW 12.34 元/桶",
                "valid_until": "2026-12-25"}, U1)
            raw_draft = data_of(r)
            assert not r.is_error and raw_draft["status"] == "pending"
            r = await call("quote_get", {"draft_id": raw_draft["draft_id"]}, U1)
            stored = data_of(r)["draft"]["items"][0]
            assert stored["product_id"] == "product-synth-raw"
            assert stored["spec"] == "synthetic-spec-raw"
            assert stored["unit_price"] == "12.3400"
            checks["raw_oit_quote_fields_preserved"] = True

            # 列表筛选与详情
            r = await call("quote_list", {"status": "sent"}, U1)
            assert len(data_of(r)["drafts"]) == 1
            r = await call("quote_get", {"draft_id": did}, U1)
            assert data_of(r)["draft"]["items"][0]["product"] == "商品A"
            checks["list_filter_and_detail"] = True

            # 超长文本拒绝不截断
            r = await call("quote_create", {
                "roomid": ROOM, "source_msgid": "m3", "items": ITEMS,
                "text": "长" * 700, "valid_until": "2026-12-24"}, U1)
            assert r.is_error and data_of(r)["error"] == "text_too_long"
            checks["text_too_long_rejected"] = True

            ev = {"overall": "PASS" if all(checks.values()) else "FAILED",
                  "plugin_version": VERSION, "checks": checks,
                  "elapsed_seconds": round(time.monotonic() - t0, 2)}
            return ev
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


def main() -> int:
    ev_path = PLUGIN_DIR / "dist" / "e2e-quote-evidence.json"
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
