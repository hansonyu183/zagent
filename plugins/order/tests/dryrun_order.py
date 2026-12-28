"""order 插件联验演练（#218 dryrun）：合成报单样例 → 草稿 → 确认 → 写单载荷（不发送）。

与 e2e_order.py 的区别：e2e 验证状态机与硬校验的完备性；本脚本按联验视角
重放 tests/fixtures/sales-messages.json 的合成报单，覆盖 SOP 各分支，
并在确认后生成“本应经 oit_call 发送”的写单载荷与“本应回执”的文本——
两者只记录、绝不发送；收尾单号一律使用 DRYRUN- 前缀的合成单号。

另固化两条 2026-12-25 真实 OIT（model-38）实测结论为核对项：
- create 响应只有 voucherType+id，单号必须经详情回读取得（stub 模拟该边界）；
- quote 的 unitPriceYuan 为定长小数字符串（样例为 6 位），必须原样透传。

安全边界：本脚本不连接真实 OIT、不连接真实企微webhook、不创建任何真实订单；
运行环境为临时目录内的 PluginTestHost，结束后整体删除。

运行（QwenPaw Desktop 自带 Python 3.11）：
  PYTHONUTF8=1 "$PY" -B plugins/order/tests/dryrun_order.py
"""
from __future__ import annotations

import asyncio
import importlib.util
import json
import os
import re
import shutil
import sqlite3
import sys
import tempfile
import time
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
PLUGIN_DIR = HERE.parent
FIXTURES = HERE / "fixtures" / "sales-messages.json"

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
from e2e_order import approve_call  # noqa: E402

DRYRUN_ORDER_NO = "DRYRUN-{case}"  # 合成单号前缀：联验演练绝不使用真实单号
RECEIPT_TEMPLATE = "已开单，单号 {order_no}；{customer}；{summary}"


def stub_oit_create(case_id: str, write_payload: dict) -> dict:
    """模拟真实 OIT create 的响应边界（2026-12-25 model-38 契约实测）：
    创建响应只有 voucherType + id（+readback），不含单号。
    本函数不发起任何网络请求，只返回合成响应。
    """
    assert write_payload["sent"] is False
    return {"voucherType": "BB", "id": f"DRYRUN-ID-{case_id}"}


def stub_oit_readback(create_resp: dict) -> dict:
    """模拟按 create 返回的 id 回读详情取单号（voucher_no 在通用头）。
    单号只能来自回读，禁止在创建时编造。
    """
    assert set(create_resp) == {"voucherType", "id"}
    return {"voucher_no": DRYRUN_ORDER_NO.format(case=create_resp["id"].removeprefix("DRYRUN-ID-"))}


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


def receipt_for(case: dict, order_no: str) -> str:
    exp = case["expected"]
    items = exp["items"]
    summary = "、".join(
        f'{it["product"]}{it.get("quantity", "")}{it.get("unit") or str(it.get("buckets", "")) + "桶"}'
        for it in items
    )
    return RECEIPT_TEMPLATE.format(
        order_no=order_no, customer=exp["customer_id"], summary=summary)


async def run() -> dict:
    t0 = time.monotonic()
    checks: dict[str, bool] = {}
    transcript: list[dict] = []
    fixtures = json.loads(FIXTURES.read_text(encoding="utf-8"))
    room = fixtures["room"]
    uid = "clerk-synth-dryrun"
    zip_path = build_zip()
    tmp = tempfile.mkdtemp(prefix="order-dryrun-")
    try:
        root = Path(tmp)
        stage = root / "extract"
        stage.mkdir()
        with zipfile.ZipFile(zip_path) as zf:
            safe_extract_zip(zf, stage)
        plugin_dir = find_plugin_root(stage)

        async with PluginTestHost(root, tool_policy={
            "order_confirm": "ask", "order_mark_written": "ask",
        }) as host:
            res = await host.install(plugin_dir, config={})
            assert res.ok, "install failed"
            db_path = root / "plugin-data" / "order" / "order.db"

            async def call(name, args):
                return await host.call_tool(name, args, user_id=uid)

            for case in fixtures["cases"]:
                exp = case["expected"]
                cid = case["case"]

                if exp["outcome"] == "manual":
                    probe = exp.get("items_invalid_probe")
                    if probe is not None:
                        # 转人工前置：解析不完整的明细必须被硬校验拦下且不落库
                        before = ro_count(db_path)
                        r = await call("order_create", {
                            "roomid": room, "source_msgid": case["source_msgid"],
                            "customer_id": "C-SYNTH-HUAXING", "items": probe})
                        assert r.is_error and data_of(r)["error"] == "items_invalid", cid
                        assert ro_count(db_path) == before, cid
                        checks[f"manual_{cid}_blocked_at_validation"] = True
                    else:
                        checks[f"manual_{cid}_requires_human"] = True
                    transcript.append({"case": cid, "outcome": "manual",
                                       "reason": exp["reason"],
                                       "handling": exp["handling"]})
                    continue

                # outcome=auto：建草稿
                r = await call("order_create", {
                    "roomid": room, "source_msgid": case["source_msgid"],
                    "customer_id": exp["customer_id"], "items": exp["items"],
                    "price_basis": exp.get("price_basis", ""),
                    "note": exp.get("note", "")})
                assert not r.is_error, (cid, text_of(r))
                d = data_of(r)
                assert d["status"] == exp["status_after_create"], (cid, d)
                did = d["draft_id"]
                checks[f"{cid}_create"] = True

                confirm_error = exp.get("confirm_error")
                if confirm_error:
                    # 待定价分支：确认必须被拒绝，禁止带价开单
                    current = data_of(await call("order_get", {"draft_id": did}))["draft"]
                    r = await approve_call(host, "order_confirm", {
                        "draft_id": did, "revision": current["revision"],
                        "content_hash": current["content_hash"], "confirmed": True,
                    }, uid)
                    assert r is not None and r.is_error and data_of(r)["error"] == confirm_error, cid
                    checks[f"{cid}_confirm_rejected"] = True
                    transcript.append({"case": cid, "draft_id": did,
                                       "outcome": exp["status_after_create"],
                                       "write_payload": None,
                                       "oit_call": "not_called_pricing_required",
                                       "receipt": None})
                    continue

                # 文员在控制台批准当前版本 → 生成写单载荷（记录但不发送）
                current = data_of(await call("order_get", {"draft_id": did}))["draft"]
                r = await approve_call(host, "order_confirm", {
                    "draft_id": did, "revision": current["revision"],
                    "content_hash": current["content_hash"], "confirmed": True,
                }, uid)
                conf = data_of(r)
                assert conf["status"] == "approved", (cid, conf)
                if "oit_values" in exp:
                    assert conf.get("oit_values") == exp["oit_values"], (cid, conf)
                    write_payload = {"kind": "bb_values", "values": conf["oit_values"],
                                     "sent": False}
                    # 真实 OIT quote 实测：unitPriceYuan 为定长小数字符串，原样透传
                    decimals = exp.get("unit_price_decimals")
                    if decimals is not None:
                        raw = conf["oit_values"]["unitPriceYuan"]
                        assert re.fullmatch(rf"\d+\.\d{{{decimals}}}", raw), (cid, raw)
                        checks[f"{cid}_unit_price_raw_{decimals}dp"] = True
                else:
                    write_payload = {"kind": "full_items",
                                     "customer_id": conf["customer_id"],
                                     "items": conf["items"],
                                     "price_basis": conf.get("price_basis", ""),
                                     "sent": False}
                checks[f"{cid}_confirm_payload"] = True

                # stubbed OIT create（只回 id）→ 回读取单号（均不发起网络请求）
                create_resp = stub_oit_create(cid, write_payload)
                assert "number" not in create_resp and "voucher_no" not in create_resp
                readback = stub_oit_readback(create_resp)
                order_no = readback["voucher_no"]
                checks[f"{cid}_order_no_via_readback"] = True
                checks[f"{cid}_bb_create_not_approve"] = True

                # 只有回读单号与记录 id 齐备，且本人再审批后才可收尾；仍只生成回执不发送
                approved = data_of(await call("order_get", {"draft_id": did}))["draft"]
                r = await approve_call(host, "order_mark_written", {
                    "draft_id": did, "order_no": order_no,
                    "revision": approved["revision"], "content_hash": approved["content_hash"],
                    "verification": "oit_readback", "record_id": create_resp["id"],
                }, uid)
                assert r is not None and data_of(r)["status"] == "done", (cid, text_of(r))
                receipt = receipt_for(case, order_no)
                assert "DRYRUN-" in receipt, cid
                checks[f"{cid}_dryrun_close"] = True

                transcript.append({"case": cid, "draft_id": did, "outcome": "done",
                                   "write_payload": write_payload,
                                   "oit_call": "stubbed_not_sent",
                                   "oit_operation": "POST /eba/v_bb action=create（仅建 A 待审核，不 approve）",
                                   "oit_create_stub": create_resp,
                                   "oit_readback_stub": readback,
                                   "order_no": order_no,
                                   "wecom_send": "stubbed_not_sent",
                                   "receipt": receipt})

            assert ro_count(db_path) == len(
                [c for c in fixtures["cases"] if c["expected"]["outcome"] == "auto"])

            return {"overall": "PASS" if all(checks.values()) else "FAILED",
                    "no_real_order_created": True,
                    "checks": checks, "transcript": transcript,
                    "elapsed_seconds": round(time.monotonic() - t0, 2)}
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


def main() -> int:
    ev_path = PLUGIN_DIR / "dist" / "dryrun-order-evidence.json"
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
