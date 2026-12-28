"""order 插件宿主端到端（#218）：真实 PluginTestHost + 发布 zip + mode=ro 回读。"""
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
    for cand in (os.environ.get("QWENPAW_SITE", ""),
                 r"D:/Program Files/QwenPaw Desktop/binaries/channel-runtime/site"):
        if cand and Path(cand).is_dir():
            site.addsitedir(cand)
            break

from qwenpaw.plugins.archive import find_plugin_root, safe_extract_zip  # noqa: E402
from qwenpaw.plugins.testing import PluginTestHost  # noqa: E402

DENIED = '{"error": "access_denied"}'
VERSION = "0.3.0"
ROOM = "room-synth-sales"
U1, U2 = "clerk-synth-1", "clerk-synth-2"
ITEMS = [{"product_id": "P1", "product": "商品A", "unit": "桶",
          "quantity": 3, "unit_price": 10.0, "amount": 30.0}]
QUOTE_ITEMS = [{"product_id": "P-RAW", "product": "商品RAW", "spec": "SPEC-RAW",
                "unit_price": "12.340000", "buckets": 3}]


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


async def approve_call(host, name, args, uid, *, channel="console", approved=True):
    task = asyncio.create_task(host.call_tool(name, args, user_id=uid, channel=channel))
    deadline = time.monotonic() + 5
    pending = []
    while time.monotonic() < deadline:
        pending = [p for p in await host.approval_requests() if p.tool_name == name]
        if pending:
            break
        await asyncio.sleep(0.02)
    assert len(pending) == 1 and not task.done(), f"{name} did not await human approval"
    assert await host.resolve_approval(pending[0].request_id, approved=approved)
    if not approved:
        try:
            await task
        except Exception:
            return None
    return await task


def confirm_args(draft):
    return {"draft_id": draft["draft_id"], "revision": draft["revision"],
            "content_hash": draft["content_hash"], "confirmed": True}


def write_args(draft, order_no, verification="oit_readback"):
    return {"draft_id": draft["draft_id"], "revision": draft["revision"],
            "content_hash": draft["content_hash"], "order_no": order_no,
            "verification": verification, "record_id": "oit-record-synth-1"}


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
        policy = {"order_confirm": "ask", "order_mark_written": "ask"}

        async with PluginTestHost(root, tool_policy=policy) as host:
            res = await host.install(plugin_dir, config={})
            assert res.ok and res.version == VERSION, "install failed"
            db_path = root / "plugin-data" / "order" / "order.db"

            async def call(name, args, uid, channel="console"):
                return await host.call_tool(name, args, user_id=uid, channel=channel)

            for bad in (
                [{"product": "商品A", "unit": "桶", "quantity": 3}],
                [{"product_id": "P1", "product": "商品A", "unit": "桶", "quantity": 0}],
                [{"product_id": "P1", "product": "商品A", "quantity": 3}],
                [dict(QUOTE_ITEMS[0], buckets=0)],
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

            args1 = {"roomid": ROOM, "source_msgid": "m1", "customer_id": "C1",
                     "items": ITEMS, "price_basis": "oit:/price@synth", "note": "合成报单"}
            r = await call("order_create", args1, U1)
            d1 = data_of(r)
            did = d1["draft_id"]
            r = await call("order_create", args1, U1)
            assert data_of(r) == {"status": "duplicate"}
            assert ro_count(db_path) == 1
            checks["create_and_dedup"] = True

            for name, args, uid in (
                ("order_get", {"draft_id": did}, ""),
                ("order_get", {"draft_id": did}, U2),
                ("order_mark_unknown", {"draft_id": did}, U2),
            ):
                r = await call(name, args, uid)
                assert r.is_error and text_of(r) == DENIED
            r = await approve_call(host, "order_confirm", confirm_args(d1), U2)
            assert r.is_error and text_of(r) == DENIED
            r = await approve_call(host, "order_confirm", confirm_args(d1), U1, channel="wecom")
            assert r.is_error and text_of(r) == DENIED
            r = await approve_call(host, "order_confirm", confirm_args(d1), U1, approved=False)
            assert r is None
            assert data_of(await call("order_get", {"draft_id": did}, U1))["draft"]["status"] == "pending"
            checks["human_console_confirmation_required"] = True

            stale = dict(confirm_args(d1), revision=2)
            r = await approve_call(host, "order_confirm", stale, U1)
            assert r.is_error and data_of(r)["error"] == "confirmation_stale"
            r = await approve_call(host, "order_confirm", confirm_args(d1), U1)
            conf = data_of(r)
            assert conf["status"] == "approved" and conf["confirmed_by"] == U1
            checks["current_version_approved_once"] = True

            # approved 只有 OIT 回读凭证可收尾；本人补录审批也不可绕过凭证规则。
            wrong = write_args(conf, "SO-WRONG", "manual_verified")
            r = await approve_call(host, "order_mark_written", wrong, U1)
            assert r.is_error and data_of(r)["error"] == "oit_readback_required"
            r = await approve_call(host, "order_mark_written", write_args(conf, "SO-001"), U1)
            assert data_of(r)["status"] == "done"
            assert data_of(await call("order_get", {"draft_id": did}, U1))["draft"]["order_no"] == "SO-001"
            checks["approved_requires_oit_readback"] = True

            r = await call("order_create", {
                "roomid": ROOM, "source_msgid": "m2", "customer_id": "C1",
                "items": [{"product_id": "P2", "product": "商品B", "unit": "件",
                           "quantity": 5, "unit_price": None}]}, U1)
            d2 = data_of(r)
            r = await approve_call(host, "order_confirm", confirm_args(d2), U1)
            assert r.is_error and data_of(r)["error"] == "pricing_required"
            assert data_of(await call("order_reject", {"draft_id": d2["draft_id"]}, U1))["status"] == "rejected"
            r = await call("order_update", {
                "draft_id": d2["draft_id"], "customer_id": "C1", "items": ITEMS,
                "price_basis": "oit:/price@synth"}, U1)
            d2u = data_of(r)
            assert d2u["revision"] == d2["revision"] + 1
            r = await approve_call(host, "order_confirm", confirm_args(d2), U1)
            assert r.is_error and data_of(r)["error"] == "confirmation_stale"
            r = await approve_call(host, "order_confirm", confirm_args(d2u), U1)
            approved2 = data_of(r)
            assert approved2["status"] == "approved"
            assert data_of(await call("order_mark_unknown", {"draft_id": d2["draft_id"]}, U1))["status"] == "unknown"
            r = await approve_call(host, "order_confirm", confirm_args(approved2), U1)
            assert r.is_error
            current2 = data_of(await call("order_get", {"draft_id": d2["draft_id"]}, U1))["draft"]
            r = await approve_call(host, "order_mark_written", write_args(current2, "SO-002"), U1)
            assert r.is_error and data_of(r)["error"] == "manual_verification_required"
            r = await approve_call(host, "order_mark_written",
                                   write_args(current2, "SO-002", "manual_verified"), U1)
            assert data_of(r)["status"] == "done"
            checks["unknown_manual_verify_no_replay"] = True

            r = await call("order_create", {
                "roomid": ROOM, "source_msgid": "m3-quote", "customer_id": "C-RAW",
                "items": QUOTE_ITEMS, "price_basis": "oit:/eba/v_bb/quote@synth"}, U1)
            d3 = data_of(r)
            r = await approve_call(host, "order_confirm", confirm_args(d3), U1)
            conf3 = data_of(r)
            assert conf3["oit_values"]["unitPriceYuan"] == "12.340000"
            assert data_of(await call("order_mark_quote_conflict", {"draft_id": d3["draft_id"]}, U1))["status"] == "needs_pricing"
            assert (await approve_call(host, "order_confirm", confirm_args(conf3), U1)).is_error
            checks["quote_conflict_requires_reconfirm"] = True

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
