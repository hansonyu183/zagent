"""报价模块模拟联验（#215）：真实企微测试群（视作客户群）+ 真实机器人 + OIT 工具边界模拟。

真实链路：真实群消息 → wecom 调度收录 → 模拟 Agent（按 SKILL 步骤调 oit-stub 取价）
→ quote 草稿 → 模拟文员审批当前版本 → wecom_send → wecom_send_status=sent → quote_mark_sent。
OIT 为 tests/oit_stub 工具边界模拟（合成商品/价格），不代表真实 OIT 联验结果。

运行（QwenPaw Desktop 自带 Python 3.11）：
  PYTHONUTF8=1 "$PY" -B plugins/quote/tests/live_quote_sim.py --webhook-env WECOM_BOT_WEBHOOK
按提示在测试群发送 4 条合成消息（A 正常询价 / B 歧义 / C 无价 / X 闲聊），其余全自动。
"""
from __future__ import annotations

import argparse
import asyncio
import json
import os
import shutil
import sys
import tempfile
import time
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
PLUGIN_DIR = HERE.parent
WECOM_DIR = PLUGIN_DIR.parent / "wecom"

sys.path.insert(0, str(WECOM_DIR / "tests"))
import live_wecom as lw  # noqa: E402
from e2e_quote import confirm_call  # noqa: E402

from qwenpaw.plugins.archive import find_plugin_root, safe_extract_zip  # noqa: E402
from qwenpaw.plugins.testing import PluginTestHost  # noqa: E402

CLERK = "clerk-synth-1"
CUSTOMER = "cust-synth-1"
VALID_UNTIL = "2026-12-24"


def build(plugin_dir: Path) -> Path:
    import importlib.util
    spec = importlib.util.spec_from_file_location(f"{plugin_dir.name}_build", plugin_dir / "build.py")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod.build()


async def call(host, name, args, uid=CLERK):
    res = await host.call_tool(name, args, user_id=uid)
    return lw.data_of(res), lw.text_of(res), res.is_error


async def review_draft(host, draft_id: str):
    detail, _, _ = await call(host, "quote_get", {"draft_id": draft_id})
    draft = detail["draft"]
    return await confirm_call(host, {
        "draft_id": draft_id, "revision": draft["revision"],
        "content_hash": draft["content_hash"], "confirmed": True,
    }, CLERK)


async def delivery_status(host, roomid: str, msgid: str, *, wait: bool):
    """queued/duplicate 均不视为送达；只有 wecom_send_status=sent 才可标记。"""
    for _ in range(30 if wait else 1):
        status, _, err = await call(host, "wecom_send_status", {
            "roomid": roomid, "kind": "quote", "source_key": msgid,
        })
        if err or status.get("status") in {"sent", "failed", "unknown"}:
            return status
        await asyncio.sleep(2)
    return {"status": "unknown", "error_code": "delivery_status_timeout"}


def scenario_rec(rec: dict, marker: str) -> dict:
    """从真实收录记录中提取一个合成场景；兼容多行批量粘贴，源键按标记隔离。"""
    scenario = dict(rec)
    text = lw.text_of_rec(rec)
    lines = [line.strip() for line in text.splitlines() if marker in line]
    if lines:
        payload = json.loads(rec["payload"])
        payload["text"] = lines[0]
        scenario["payload"] = json.dumps(payload, ensure_ascii=False)
    scenario["msgid"] = f"{rec['msgid']}#{marker}"
    return scenario


async def agent_handle_message(host, roomid, rec) -> dict:
    """模拟 Agent 按报价 SKILL 处理一条已入库消息（解析规则仅覆盖本模拟场景）。"""
    msgid = rec["msgid"]
    text = lw.text_of_rec(rec)

    if "合成商品B" in text:
        # 歧义：列候选，不建草稿、不发送
        _, _, _ = await call(host, "oit_apis", {"keyword": "商品"})
        found, _, _ = await call(host, "oit_call", {"action": "find_product", "keyword": "合成商品B"})
        assert len(found["candidates"]) == 2, "expected two candidates for B"
        return {"outcome": "ambiguous_candidates", "candidates": len(found["candidates"])}

    if "合成商品A" not in text and "合成商品C" not in text:
        return {"outcome": "silence"}  # 意图不清，沉默

    product = "合成商品A" if "合成商品A" in text else "合成商品C"
    found, _, _ = await call(host, "oit_call", {"action": "find_product", "keyword": product})
    assert len(found["candidates"]) == 1, "expected unique product hit"
    prod = found["candidates"][0]
    price, _, _ = await call(host, "oit_call", {
        "action": "get_price", "customer_id": CUSTOMER, "product_id": prod["id"]})
    unit_price = price["unit_price"]
    quantity = 3 if "3" in text else None

    if unit_price is None:
        quote_text = f"{prod['name']}：待人工定价。本报价 {VALID_UNTIL} 内有效，以正式订单为准。"
        items = [{"product": prod["name"], "unit": prod["unit"], "unit_price": None}]
    else:
        total = f"；{quantity} {prod['unit']}合计 {unit_price * quantity:g} 元" if quantity else ""
        quote_text = (f"{prod['name']} {unit_price:g} 元/{prod['unit']}{total}。"
                      f"本报价 {VALID_UNTIL} 内有效，以正式订单为准。")
        items = [{"product": prod["name"], "unit": prod["unit"], "unit_price": unit_price,
                  "quantity": quantity,
                  "amount": unit_price * quantity if quantity else None}]

    created, _, err = await call(host, "quote_create", {
        "roomid": roomid, "source_msgid": msgid, "items": items,
        "price_basis": price["price_basis"], "text": quote_text, "valid_until": VALID_UNTIL})
    if created.get("status") == "duplicate":
        # duplicate 只说明已有草稿；必须先查本人草稿状态，待审/待定价绝不再次发送。
        listed, _, list_err = await call(host, "quote_list", {})
        matches = [d for d in listed.get("drafts", [])
                   if d.get("roomid") == roomid and d.get("source_msgid") == msgid]
        if list_err or len(matches) != 1:
            return {"outcome": "duplicate_manual"}
        existing = matches[0]
        draft_id = existing["id"]  # quote_list 摘要主键字段为 id，quote_get 入参为 draft_id
        if existing["status"] == "sent":
            return {"outcome": "duplicate_replay_ok"}
        if existing["status"] != "approved":
            return {"outcome": "duplicate_waiting_review",
                    "draft_status": existing["status"]}
        detail, _, get_err = await call(host, "quote_get", {"draft_id": draft_id})
        assert not get_err and detail["draft"]["status"] == "approved"
        submitted, _, _ = await call(host, "wecom_send", {
            "roomid": roomid, "text": detail["draft"]["text"],
            "kind": "quote", "source_key": msgid})
        assert submitted["status"] in {"queued", "duplicate"}
        delivered = await delivery_status(host, roomid, msgid, wait=True)
        if delivered["status"] != "sent":
            return {"outcome": "delivery_unconfirmed_manual",
                    "delivery_status": delivered["status"]}
        marked, _, mark_err = await call(
            host, "quote_mark_sent", {"draft_id": draft_id})
        assert not mark_err and marked["status"] == "sent"
        return {"outcome": "duplicate_replay_ok"}
    assert not err, f"quote_create failed: {created}"
    did = created["draft_id"]

    if unit_price is None:
        conf_res = await review_draft(host, did)
        conf = lw.data_of(conf_res)
        assert conf_res.is_error and conf["error"] == "pricing_required", \
            "needs_pricing must not confirm"
        return {"outcome": "needs_pricing_not_sent", "draft_status": created["status"]}

    # 模拟文员在宿主审批入口亲自确认当前版本。
    conf_res = await review_draft(host, did)
    conf = lw.data_of(conf_res)
    assert conf["status"] == "approved"
    submitted, _, _ = await call(host, "wecom_send", {
        "roomid": roomid, "text": conf["text"], "kind": "quote", "source_key": msgid})
    assert submitted["status"] == "queued", f"quote send failed: {submitted}"
    delivered = await delivery_status(host, roomid, msgid, wait=True)
    assert delivered["status"] == "sent", f"quote not delivered: {delivered}"
    marked, _, _ = await call(host, "quote_mark_sent", {"draft_id": did})
    assert marked["status"] == "sent"
    return {"outcome": "quoted_and_sent", "draft_id": did}


async def run_sim(args) -> dict:
    t0 = time.monotonic()
    ev: dict = {"test": "#215 报价模拟联验（真实群+真实机器人，OIT 为工具边界模拟）",
                "checks": {}, "outcomes": {}, "counts": {}}
    env = lw.load_env_file(lw.find_env_file(args.env))
    corpid = env.get("WECOM_CORPID", "").strip()
    secret = env.get("WECOM_ARCHIVE_SECRET", "").strip()
    key_path = env.get("WECOM_PRIVATE_KEY", "").strip()
    webhook = env.get(args.webhook_env, "").strip() or os.environ.get(args.webhook_env, "").strip()
    if not corpid or not secret or not key_path or not webhook.startswith("http"):
        ev.update({"overall": "BLOCKED", "error_code": "missing_credentials_or_webhook"})
        return ev
    os.environ[args.webhook_env] = webhook
    dll = lw.find_sdk_lib(args.sdk_lib)
    key_map = {}
    if env.get("WECOM_PRIVATE_KEYS_JSON"):
        key_map = {str(k): str(v) for k, v in json.loads(env["WECOM_PRIVATE_KEYS_JSON"]).items()}
    roomid = args.roomid or ""
    if not roomid:
        try:
            roomid, _ = lw.discover_roomid(corpid, secret, dll, key_path, key_map, args.marker)
        except Exception as exc:
            ev.update({"overall": "BLOCKED",
                       "error_code": f"preflight_{getattr(exc, 'code', None) or type(exc).__name__}"})
            return ev
        if not roomid:
            ev.update({"overall": "BLOCKED", "error_code": "synthetic_marker_not_found"})
            return ev
    ev["roomid_sha256_12"] = lw.short_hash(roomid)

    tmp = tempfile.mkdtemp(prefix="quote-live-sim-")
    try:
        root = Path(tmp)
        installed = {}
        for name, cfg_key in (("wecom", None), ("quote", None), ("oit_stub", None)):
            plugin_dir = WECOM_DIR if name == "wecom" else (
                PLUGIN_DIR if name == "quote" else HERE / "oit_stub")
            if name == "oit_stub":
                # 夹具无 build.py，直接以目录安装
                installed[name] = (HERE / "oit_stub", None)
                continue
            zip_path = build(plugin_dir)
            stage = root / f"extract-{name}"
            stage.mkdir()
            with zipfile.ZipFile(zip_path) as zf:
                safe_extract_zip(zf, stage)
            installed[name] = (find_plugin_root(stage), None)

        async with PluginTestHost(root, tool_policy={"quote_confirm": "ask"}) as host:
            res = await host.install(installed["wecom"][0], config={
                "archive_secret": secret,
                "datasets": [{
                    "id": lw.DS_ID, "corpid": corpid, "scopes": [roomid],
                    "start_cursor": "0", "page_limit": 100,
                    "persist_body": True, "persist_fields": ["text"], "visible_fields": ["text"],
                    "source": {"type": "sdk", "library_path": str(dll),
                               "private_key_path": key_path, "private_keys": key_map,
                               "secret_env": "WECOM_ARCHIVE_SECRET", "timeout_seconds": 15},
                }],
                "sync_grants": {CLERK: [lw.DS_ID]},
                "read_grants": {CLERK: [{"dataset_id": lw.DS_ID, "corpid": corpid, "rooms": [roomid]}]},
                "send_grants": {CLERK: [roomid]},
                "schedule": {"enabled": True, "interval_seconds": 5, "max_backoff_seconds": 60},
                "outbound": {"enabled": True, "auto_ack": False,
                             "targets": [{"roomid": roomid, "secret_ref": args.webhook_env}]},
            })
            assert res.ok, "wecom install failed"
            res = await host.install(installed["quote"][0], config={
                "room_customers": [{"roomid": roomid, "customer_id": CUSTOMER}]})
            assert res.ok, "quote install failed"
            res = await host.install(installed["oit_stub"][0], config={})
            assert res.ok, "oit stub install failed"
            ev["checks"]["three_plugins_installed"] = True
            db_path = root / "plugin-data" / "wecom" / "wecom.db"

            # 等待调度完成基线收录
            baseline = set()
            deadline = time.monotonic() + 120
            while time.monotonic() < deadline:
                baseline = {r["msgid"] for r in lw.db_records(db_path, roomid)}
                if baseline:
                    break
                await asyncio.sleep(2)
            assert baseline, "scheduled baseline ingest empty"

            print(
                "\n>>> 请在测试群（视作客户群）发送以下 4 条合成消息：\n"
                ">>>   1. SYNTH-Q-A 合成商品A 3桶 什么价   （正常询价，将真实收到机器人报价）\n"
                ">>>   2. SYNTH-Q-B 合成商品B 报价        （歧义，应只给候选不报价）\n"
                ">>>   3. SYNTH-Q-C 合成商品C 什么价      （无价，应待人工定价不发出）\n"
                ">>>   4. SYNTH-Q-X 今天天气不错          （闲聊，应沉默）\n"
                f">>> A 一收录就先真实报价；其余场景在 {args.wait_seconds} 秒内等待自动收录。\n", flush=True)
            deadline = time.monotonic() + args.wait_seconds
            new_recs: dict[str, dict] = {}
            a_done = False
            while time.monotonic() < deadline and len(new_recs) < 4:
                # 按标记在全库识别模拟消息（不去除基线），支持中断后重跑复用已发消息
                for r in lw.db_records(db_path, roomid):
                    body = lw.text_of_rec(r)
                    for marker in ("SYNTH-Q-A", "SYNTH-Q-B", "SYNTH-Q-C", "SYNTH-Q-X"):
                        if marker in body:
                            new_recs[marker] = r
                if "SYNTH-Q-A" in new_recs and not a_done:
                    # 正常询价不等其余场景：建草稿→审价→真实机器人报价→标记发送；再重放验证去重
                    out_a = await agent_handle_message(host, roomid, scenario_rec(new_recs["SYNTH-Q-A"], "SYNTH-Q-A"))
                    assert out_a["outcome"] == "quoted_and_sent", out_a
                    ev["outcomes"]["A"] = out_a["outcome"]
                    out_a2 = await agent_handle_message(host, roomid, scenario_rec(new_recs["SYNTH-Q-A"], "SYNTH-Q-A"))
                    assert out_a2["outcome"] == "duplicate_replay_ok", out_a2
                    ev["checks"]["quote_sent_and_replay_dedup"] = True
                    a_done = True
                    print(">>> A 报价已提交真实机器人发送；继续等待其余场景。\n", flush=True)
                if len(new_recs) < 4:
                    await asyncio.sleep(3)
            if len(new_recs) < 4:
                ev.update({"overall": "INCOMPLETE", "error_code": "simulation_messages_timeout",
                           "received": sorted(new_recs)})
                return ev
            ev["checks"]["all_four_scenarios_auto_ingested"] = True

            out_b = await agent_handle_message(
                host, roomid, scenario_rec(new_recs["SYNTH-Q-B"], "SYNTH-Q-B"))
            assert out_b["outcome"] == "ambiguous_candidates" and out_b["candidates"] == 2, out_b
            ev["outcomes"]["B"] = out_b["outcome"]
            ev["checks"]["ambiguity_candidates_no_draft"] = True

            out_c = await agent_handle_message(
                host, roomid, scenario_rec(new_recs["SYNTH-Q-C"], "SYNTH-Q-C"))
            assert out_c["outcome"] == "needs_pricing_not_sent", out_c
            ev["outcomes"]["C"] = out_c["outcome"]
            ev["checks"]["needs_pricing_not_sent"] = True

            out_x = await agent_handle_message(
                host, roomid, scenario_rec(new_recs["SYNTH-Q-X"], "SYNTH-Q-X"))
            assert out_x["outcome"] == "silence", out_x
            ev["outcomes"]["X"] = out_x["outcome"]
            ev["checks"]["chitchat_silence"] = True

            # 只应有 1 条报价出站且最终 sent；B/C/X 不得产生草稿
            deadline = time.monotonic() + 60
            while time.monotonic() < deadline:
                sent_rows = lw.ro_query(db_path,
                    "SELECT kind, status FROM outbox WHERE kind='quote'")
                if sent_rows and all(r["status"] == "sent" for r in sent_rows):
                    break
                await asyncio.sleep(2)
            assert len(sent_rows) == 1 and sent_rows[0]["status"] == "sent", \
                f"exactly one quote should be sent: {sent_rows}"
            ev["checks"]["exactly_one_real_quote_sent"] = True
            quote_db = root / "plugin-data" / "quote" / "quote.db"
            draft_rows = lw.ro_query(quote_db, "SELECT status, COUNT(*) AS n FROM drafts GROUP BY status")
            counts = {r["status"]: r["n"] for r in draft_rows}
            assert counts.get("sent") == 1 and counts.get("needs_pricing") == 1 \
                and len(draft_rows) == 2, f"unexpected draft states: {counts}"
            ev["checks"]["draft_states_match_outcomes"] = True
            ev["counts"]["drafts"] = counts

            ev["overall"] = "PASS" if all(ev["checks"].values()) else "FAILED"
            ev["elapsed_seconds"] = round(time.monotonic() - t0, 2)
            return ev
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


def main() -> int:
    parser = argparse.ArgumentParser(description="#215 报价模拟联验")
    parser.add_argument("--env", default=None)
    parser.add_argument("--sdk-lib", default=None)
    parser.add_argument("--marker", default="SYNTH-REAL-")
    parser.add_argument("--roomid", default=None)
    parser.add_argument("--webhook-env", default="WECOM_BOT_WEBHOOK")
    parser.add_argument("--wait-seconds", type=int, default=300)
    args = parser.parse_args()

    ev_path = PLUGIN_DIR / "dist" / "live-quote-sim-evidence.json"
    ev_path.parent.mkdir(parents=True, exist_ok=True)
    try:
        ev = asyncio.run(run_sim(args))
    except KeyboardInterrupt:
        ev = {"overall": "INTERRUPTED", "error_code": "user_cancelled"}
    except AssertionError as exc:
        msg = str(exc)
        safe = msg if msg and len(msg) < 150 and "=" not in msg else "assertion_failed"
        ev = {"overall": "FAILED", "error_code": safe}
    except Exception as exc:
        ev = {"overall": "FAILED", "error_code": getattr(exc, "code", None) or type(exc).__name__}

    ev_path.write_text(json.dumps(ev, ensure_ascii=False, indent=2), encoding="utf-8")
    print("\n=== LIVE QUOTE SIM EVIDENCE (sanitized) ===")
    print(json.dumps(ev, ensure_ascii=False, indent=2))
    return 0 if ev.get("overall") == "PASS" else (3 if ev.get("overall") == "BLOCKED" else 2)


if __name__ == "__main__":
    raise SystemExit(main())
