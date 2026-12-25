"""真实复验：#210 近实时调度 + #211 群机器人出站（真实企微 + 真实 PluginTestHost 发布包）。

与 Testing 4 相同的公开入口与独立 mode=ro 回读；差异：安装时开启 schedule 与 outbound，
全程不调用 wecom_sync，验证「新消息自动入库（trigger=schedule）→ 机器人自动回『收到』」，
以及 wecom_send 业务出站、去重、白名单拒绝、超长拒绝与输出脱敏。

前置：live_wecom.py 的全部前置 + 机器人已进测试群，webhook URL 存 .env 或环境变量
（默认变量名 WECOM_OUTBOUND_WEBHOOK，可用 --webhook-env 指定；URL 本体绝不入证据/日志）。

运行（QwenPaw Desktop 自带 Python 3.11）：
  PYTHONUTF8=1 "$PY" -B plugins/wecom/tests/live_schedule_outbound.py
脚本会提示在测试群发送一条含增量标记的合成消息，之后全自动核对，无需人工触发同步。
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

sys.path.insert(0, str(HERE))
import live_wecom as lw  # noqa: E402 复用环境/凭证装载、SDK 预检、构建与只读回读

from qwenpaw.plugins.archive import find_plugin_root, safe_extract_zip  # noqa: E402
from qwenpaw.plugins.testing import PluginTestHost  # noqa: E402

PLUGIN_VERSION = "0.4.0"
DS_ID = lw.DS_ID
SYNC_USER = lw.SYNC_USER
SEND_USER = "live-send-only-synth"


async def status(host):
    res = await lw.call(host, "wecom_sync_status", {}, SYNC_USER)
    assert res.is_error is False, "status denied for sync user"
    return lw.data_of(res), lw.text_of(res)


async def run_live(args) -> dict:
    t0 = time.monotonic()
    ev: dict = {
        "test": "#210/#211 真实复验：调度自动收录 + 机器人出站（schedule + outbound + auto_ack）",
        "plugin_version": PLUGIN_VERSION,
        "data_source_type": "sdk",
        "schedule": {"enabled": True, "interval_seconds": 5},
        "checks": {}, "counts": {},
    }
    env = lw.load_env_file(lw.find_env_file(args.env))
    corpid = env.get("WECOM_CORPID", "").strip()
    secret = env.get("WECOM_ARCHIVE_SECRET", "").strip()
    key_path = env.get("WECOM_PRIVATE_KEY", "").strip()
    webhook = env.get(args.webhook_env, "").strip() or os.environ.get(args.webhook_env, "").strip()
    if not corpid or not secret or not key_path or not Path(key_path).is_file():
        ev.update({"overall": "BLOCKED", "error_code": "missing_archive_credentials"})
        return ev
    if not webhook.startswith("http"):
        ev.update({"overall": "BLOCKED", "error_code": "outbound_webhook_missing_in_env"})
        return ev
    # webhook 仅放进测试进程环境变量（secret_ref 同名回退），不落配置明文、不写证据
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

    zip_path = lw.build_zip()
    tmp = tempfile.mkdtemp(prefix="wecom-live-sched-out-")
    try:
        root = Path(tmp)
        stage = root / "extract"
        stage.mkdir()
        with zipfile.ZipFile(zip_path) as zf:
            safe_extract_zip(zf, stage)
        plugin_dir = find_plugin_root(stage)
        cfg = {
            "archive_secret": secret,
            "datasets": [{
                "id": DS_ID, "corpid": corpid, "scopes": [roomid],
                "start_cursor": "0", "page_limit": 100,
                "persist_body": True, "persist_fields": ["text"], "visible_fields": ["text"],
                "source": {
                    "type": "sdk", "library_path": str(dll),
                    "private_key_path": key_path, "private_keys": key_map,
                    "secret_env": "WECOM_ARCHIVE_SECRET", "timeout_seconds": 15,
                },
            }],
            "sync_grants": {SYNC_USER: [DS_ID]},
            "send_grants": {SEND_USER: [roomid]},
            "schedule": {"enabled": True, "interval_seconds": 5, "max_backoff_seconds": 60},
            "outbound": {
                "enabled": True, "auto_ack": True,
                "targets": [{"roomid": roomid, "secret_ref": args.webhook_env}],
            },
        }

        async with PluginTestHost(root) as host:
            res = await host.install(plugin_dir, config=cfg)
            assert res.ok and res.version == PLUGIN_VERSION, "plugin install failed"
            db_path = root / "plugin-data" / "wecom" / "wecom.db"

            # 1. 调度自动完成首次收录（全程不调 wecom_sync）
            deadline = time.monotonic() + 120
            first = None
            while time.monotonic() < deadline:
                sd, raw = await status(host)
                assert webhook not in raw and corpid not in raw and secret not in raw \
                    and roomid not in raw, "status output leaked sensitive content"
                ds_state = sd["scheduler"]["datasets"][0]
                if ds_state["last_run_id"]:
                    first = (sd, ds_state)
                    break
                await asyncio.sleep(2)
            assert first is not None, "scheduler did not run within 120s"
            sd, ds_state = first
            assert sd["scheduler"]["enabled"] and sd["scheduler"]["interval_seconds"] == 5
            assert sd["run"]["trigger"] == "schedule", "first run must be triggered by schedule"
            assert sd["run"]["status"] in ("succeeded", "no_change")
            rows0 = lw.db_records(db_path, roomid)
            assert rows0, "scheduled initial sync inserted no records"
            baseline_msgids = {r["msgid"] for r in rows0}
            ev["checks"]["scheduled_initial_ingest_without_manual_trigger"] = True
            ev["checks"]["status_output_sanitized"] = True
            ev["counts"]["initial_rows"] = len(rows0)

            # 2. wecom_send 负例：同步权不授予发送权、白名单外群拒绝、超长不截断
            no_send_grant = await lw.call(host, "wecom_send",
                                          {"roomid": roomid, "text": "不应发送"}, SYNC_USER)
            assert no_send_grant.is_error and lw.text_of(no_send_grant) == lw.DENIED_TEXT
            denied = await lw.call(host, "wecom_send",
                                   {"roomid": "room-not-configured", "text": "x"}, SYNC_USER)
            assert denied.is_error and lw.text_of(denied) == lw.DENIED_TEXT
            too_long = await lw.call(host, "wecom_send",
                                     {"roomid": roomid, "text": "长" * 700}, SEND_USER)
            assert too_long.is_error and lw.data_of(too_long)["error_code"] == "text_too_long"
            ev["checks"]["send_whitelist_denied_and_too_long_rejected"] = True

            # 3. wecom_send 业务出站：真实机器人发送 + 同业务键去重
            out_text = f"{args.marker}OUT-001 出站通道合成测试"
            q1 = await lw.call(host, "wecom_send", {
                "roomid": roomid, "text": out_text,
                "kind": "message", "source_key": "live-out-001",
            }, SEND_USER)
            assert not q1.is_error and lw.data_of(q1)["status"] == "queued"
            q2 = await lw.call(host, "wecom_send", {
                "roomid": roomid, "text": out_text,
                "kind": "message", "source_key": "live-out-001",
            }, SEND_USER)
            assert lw.data_of(q2)["status"] == "duplicate", "same business key must dedup"
            deadline = time.monotonic() + 60
            delivered = None
            while time.monotonic() < deadline:
                result = await lw.call(host, "wecom_send_status", {
                    "roomid": roomid, "kind": "message", "source_key": "live-out-001",
                }, SEND_USER)
                assert not result.is_error
                delivered = lw.data_of(result)
                if delivered["status"] == "sent":
                    break
                assert delivered["status"] in {"pending", "sending"}
                await asyncio.sleep(2)
            assert delivered and delivered["status"] == "sent", "business send not sent in 60s"
            q3 = await lw.call(host, "wecom_send", {
                "roomid": roomid, "text": out_text,
                "kind": "message", "source_key": "live-out-001",
            }, SEND_USER)
            assert lw.data_of(q3)["status"] == "duplicate"
            assert lw.data_of(q3)["delivery_status"] == "sent"
            ev["checks"]["wecom_send_real_robot_sent_and_dedup"] = True
            ev["checks"]["independent_send_grant_and_controlled_status"] = True

            # 4. 增量：新消息自动入库 + 机器人自动回「收到」（无人工触发）
            print(
                f"\n>>> 调度与业务出站已通过。现在请在测试群发送一条包含「{args.incremental_marker}」的新消息。\n"
                f">>> 脚本在 {args.wait_seconds} 秒内等待自动收录与机器人自动应答，全程不手动同步。\n",
                flush=True,
            )
            deadline = time.monotonic() + args.wait_seconds
            new_hit = None
            while time.monotonic() < deadline and new_hit is None:
                new_rows = [
                    r for r in lw.db_records(db_path, roomid)
                    if r["msgid"] not in baseline_msgids
                    and args.incremental_marker in lw.text_of_rec(r)
                ]
                if new_rows:
                    new_hit = new_rows[0]
                    break
                await asyncio.sleep(3)
            if new_hit is None:
                ev["overall"] = "INCOMPLETE"
                ev["error_code"] = "incremental_marker_timeout"
                ev["elapsed_seconds"] = round(time.monotonic() - t0, 2)
                return ev
            msg_ts = int(new_hit["msgtime"])
            if msg_ts > 10**12:
                msg_ts = msg_ts / 1000  # 存档 msgtime 为毫秒
            ingest_delay = round(time.time() - msg_ts, 1)
            ev["counts"]["incremental_ingest_delay_seconds"] = ingest_delay
            ev["checks"]["incremental_auto_ingest_p95_budget_60s"] = 0 <= ingest_delay <= 60

            ack_sent = False
            deadline = time.monotonic() + 90
            while time.monotonic() < deadline:
                ack_rows = lw.ro_query(
                    db_path, "SELECT status FROM outbox WHERE kind='ack'")
                if ack_rows and all(r["status"] == "sent" for r in ack_rows):
                    ack_sent = True
                    break
                await asyncio.sleep(2)
            assert ack_sent, "auto_ack not sent within 90s"
            ev["checks"]["auto_ack_real_robot_sent"] = True

            # 5. 复放：继续等待一个调度周期，ack 不产生新增（防自循环/不刷屏）
            ack_count = len(lw.ro_query(db_path, "SELECT id FROM outbox WHERE kind='ack'"))
            await asyncio.sleep(15)
            ack_count2 = len(lw.ro_query(db_path, "SELECT id FROM outbox WHERE kind='ack'"))
            check_ok = ack_count2 == ack_count
            ev["checks"]["auto_ack_no_self_loop"] = check_ok
            assert check_ok, "ack self-loop detected"

            ev["overall"] = "PASS" if all(ev["checks"].values()) else "FAILED"
            ev["elapsed_seconds"] = round(time.monotonic() - t0, 2)
            return ev
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


def main() -> int:
    parser = argparse.ArgumentParser(description="#210/#211 真实复验：调度 + 机器人出站")
    parser.add_argument("--env", default=None)
    parser.add_argument("--sdk-lib", default=None)
    parser.add_argument("--marker", default="SYNTH-REAL-")
    parser.add_argument("--roomid", default=None)
    parser.add_argument("--webhook-env", default="WECOM_OUTBOUND_WEBHOOK",
                        help="存放群机器人 webhook URL 的环境变量/.env 键名")
    parser.add_argument("--incremental-marker", default="SYNTH-REAL-ACK")
    parser.add_argument("--wait-seconds", type=int, default=300)
    args = parser.parse_args()

    ev_path = PLUGIN_DIR / "dist" / "live-schedule-outbound-evidence.json"
    ev_path.parent.mkdir(parents=True, exist_ok=True)
    try:
        ev = asyncio.run(run_live(args))
    except KeyboardInterrupt:
        ev = {"overall": "INTERRUPTED", "error_code": "user_cancelled"}
    except AssertionError as exc:
        msg = str(exc)
        safe = msg if msg and len(msg) < 120 and "=" not in msg else "assertion_failed"
        ev = {"overall": "FAILED", "error_code": safe}
    except Exception as exc:
        ev = {"overall": "FAILED", "error_code": getattr(exc, "code", None) or type(exc).__name__}

    ev_path.write_text(json.dumps(ev, ensure_ascii=False, indent=2), encoding="utf-8")
    print("\n=== LIVE SCHEDULE/OUTBOUND EVIDENCE (sanitized) ===")
    print(json.dumps(ev, ensure_ascii=False, indent=2))
    return 0 if ev.get("overall") == "PASS" else (3 if ev.get("overall") == "BLOCKED" else 2)


if __name__ == "__main__":
    raise SystemExit(main())
