"""#210 调度与 #211 出站的离线单元回归（合成数据，不访问真实企微/网络）。

运行：PYTHONUTF8=1 python -B plugins/wecom/tests/unit_schedule_outbound.py
覆盖：配置解析与缺省、runs.trigger 迁移、outbox 去重、调度退避/暂停/恢复、
出站合并应答、失败重试与上限、结果不明不自动重发、白名单之外拒绝出站。
"""
from __future__ import annotations

import asyncio
import json
import os
import sqlite3
import sys
import tempfile
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from wecom_core.config import parse_settings  # noqa: E402
from wecom_core.outbound import ACK_TEXT, OutboundSender  # noqa: E402
from wecom_core.scheduler import Scheduler  # noqa: E402
from wecom_core.store import Store  # noqa: E402

CHECKS: list[tuple[str, bool]] = []


def check(name: str, ok: bool) -> None:
    CHECKS.append((name, bool(ok)))
    print(f"{'PASS' if ok else 'FAIL'} {name}")


def make_settings(**overrides):
    raw = {
        "datasets": [{
            "id": "D1", "corpid": "C1", "scopes": ["R1", "R2"],
            "persist_body": True, "persist_fields": ["text"],
            "source": {"type": "http", "base_url": "http://127.0.0.1/mock"},
        }],
        "sync_grants": {"u1": ["D1"]},
    }
    raw.update(overrides)
    return parse_settings(raw)


def test_config() -> None:
    s = make_settings()
    check("config_default_schedule_disabled",
          not s.schedule.enabled and s.schedule.interval_seconds == 15
          and s.schedule.max_backoff_seconds == 300)
    check("config_default_outbound_disabled",
          not s.outbound.enabled and not s.outbound.auto_ack and s.outbound.targets == ())

    s = make_settings(schedule={"enabled": True, "interval_seconds": 30,
                                "max_backoff_seconds": 60})
    check("config_schedule_valid_values",
          s.schedule.enabled and s.schedule.interval_seconds == 30
          and s.schedule.max_backoff_seconds == 60)

    for bad in (0, 301, "x", True, None):
        s = make_settings(schedule={"enabled": True, "interval_seconds": bad})
        if s.schedule.interval_seconds != 15:
            check(f"config_interval_invalid_{bad!r}", False)
            break
    else:
        check("config_interval_invalid_values_fallback", True)

    s = make_settings(outbound={"enabled": True, "auto_ack": True, "targets": [
        {"roomid": "R1", "secret_ref": "WECOM_WH_R1"},
        {"roomid": "R3", "secret_ref": "WECOM_WH_R3"},   # 非收录白名单，必须剔除
        {"roomid": "R1", "secret_ref": "WECOM_WH_DUP"},  # 重复群，必须剔除
        {"roomid": "R2"},                                 # 缺 secret_ref，必须剔除
    ]})
    check("config_outbound_targets_whitelist_subset",
          len(s.outbound.targets) == 1
          and s.outbound.targets[0].roomid == "R1"
          and s.outbound.targets[0].secret_ref == "WECOM_WH_R1")
    check("config_outbound_target_lookup",
          s.outbound.target_for("R1") is not None and s.outbound.target_for("R3") is None)


def test_store(tmp: Path) -> None:
    store = Store(str(tmp / "a.db"))
    try:
        store.start_run("r1", "D1", "k", "schedule")
        store.finish_run("r1", "succeeded", None, None, None)
        run = store.get_run("r1", ["D1"])
        check("store_run_trigger_schedule", run is not None and run["trigger"] == "schedule")
        store.start_run("r2", "D1", "k")
        store.finish_run("r2", "succeeded", None, None, None)
        check("store_run_trigger_default_manual",
              store.get_run("r2", ["D1"])["trigger"] == "manual")

        check("store_outbox_enqueue_dedup",
              store.enqueue_outbox("m1", "quote", "R1", "报价 A")
              and not store.enqueue_outbox("m1", "quote", "R1", "报价 A")
              and store.enqueue_outbox("m1", "order_receipt", "R1", "回执 A"))
        check("store_outbox_due", len(store.due_outbox(int(time.time() * 1000))) == 2)
        summary = store.outbox_summary()
        check("store_outbox_summary", summary.get("pending") == 2)
    finally:
        store.close()

    # 既有库迁移：无 trigger 列的旧 runs 表 + 历史行，打开后补列且默认 manual
    old = tmp / "old.db"
    conn = sqlite3.connect(old)
    conn.execute("""CREATE TABLE runs (
        run_id TEXT PRIMARY KEY, dataset_id TEXT NOT NULL, scope_key TEXT NOT NULL,
        status TEXT NOT NULL, inserted INTEGER NOT NULL DEFAULT 0,
        updated INTEGER NOT NULL DEFAULT 0, duplicate INTEGER NOT NULL DEFAULT 0,
        failed_stage TEXT, error_code TEXT, hint TEXT,
        started_at INTEGER NOT NULL, finished_at INTEGER)""")
    conn.execute("INSERT INTO runs(run_id,dataset_id,scope_key,status,started_at) "
                 "VALUES('legacy','D1','k','succeeded',1)")
    conn.commit()
    conn.close()
    store = Store(str(old))
    try:
        legacy = store.get_run("legacy", ["D1"])
        check("store_legacy_runs_migrated",
              legacy is not None and legacy["trigger"] == "manual")
    finally:
        store.close()


class FakeSync:
    def __init__(self, results):
        self.results = list(results)
        self.stopping = False
        self.calls: list[tuple[str, str]] = []

    async def run(self, datasets, store, resolve_token, trigger="manual"):
        self.calls.append((datasets[0].id, trigger))
        r = self.results.pop(0) if self.results else {"status": "no_change", "run_id": None}
        return [r]


def make_scheduler(fake, settings_box, store):
    return Scheduler(fake, lambda: settings_box[0], lambda: store,
                     lambda ds: "token")


def test_scheduler(tmp: Path) -> None:
    store = Store(str(tmp / "sched.db"))
    try:
        settings_box = [make_settings(schedule={
            "enabled": True, "interval_seconds": 5, "max_backoff_seconds": 15})]

        # 缺省关闭：不产生任何调用
        fake = FakeSync([])
        off_box = [make_settings()]
        sch = make_scheduler(fake, off_box, store)
        asyncio.run(sch._tick())
        check("scheduler_disabled_no_calls", fake.calls == [])

        # 成功：按 interval 安排下一轮，未到期不重复跑；trigger=schedule
        fake = FakeSync([{"status": "succeeded", "run_id": "s1"}])
        sch = make_scheduler(fake, settings_box, store)
        asyncio.run(sch._tick())
        st = sch._state["D1"]
        check("scheduler_success_trigger_and_schedule",
              fake.calls == [("D1", "schedule")] and st["next_run_at"] > 0
              and st["consecutive_failures"] == 0 and st["last_status"] == "succeeded")
        asyncio.run(sch._tick())
        check("scheduler_not_due_no_extra_call", len(fake.calls) == 1)
        snap = sch.snapshot(settings_box[0])
        check("scheduler_snapshot_fields",
              snap["enabled"] and snap["interval_seconds"] == 5
              and snap["datasets"][0]["last_run_id"] == "s1")

        # 瞬时失败：指数退避并封顶
        fake = FakeSync([
            {"status": "failed", "run_id": "f1", "failed_stage": "source_fetch"},
            {"status": "failed", "run_id": "f2", "failed_stage": "source_fetch"},
        ])
        sch = make_scheduler(fake, settings_box, store)
        now = int(time.time() * 1000)
        asyncio.run(sch._tick())
        st = sch._state["D1"]
        d1 = st["next_run_at"] - now
        check("scheduler_transient_backoff_1", st["consecutive_failures"] == 1
              and 9000 <= d1 <= 11000 and not st["paused"])  # 5*2=10s
        st["next_run_at"] = 0
        now = int(time.time() * 1000)
        asyncio.run(sch._tick())
        st = sch._state["D1"]
        d2 = st["next_run_at"] - now
        check("scheduler_transient_backoff_capped", st["consecutive_failures"] == 2
              and 14000 <= d2 <= 16000)  # min(5*4,15)=15s 封顶

        # 撞车 busy：跳过本轮，不计失败
        fake = FakeSync([{"status": "busy", "run_id": None}])
        sch = make_scheduler(fake, settings_box, store)
        asyncio.run(sch._tick())
        check("scheduler_busy_not_failure",
              sch._state["D1"]["consecutive_failures"] == 0 and len(fake.calls) == 1)

        # 硬失败：暂停；手动同步成功后恢复
        fake = FakeSync([
            {"status": "failed", "run_id": "h1", "failed_stage": "source_auth"},
            {"status": "no_change", "run_id": "h2"},
        ])
        sch = make_scheduler(fake, settings_box, store)
        asyncio.run(sch._tick())
        check("scheduler_hard_failure_paused", sch._state["D1"]["paused"])
        asyncio.run(sch._tick())
        check("scheduler_paused_no_calls", len(fake.calls) == 1)
        store.start_run("manual1", "D1", "k", "manual")
        store.finish_run("manual1", "succeeded", None, None, None)
        asyncio.run(sch._tick())
        check("scheduler_manual_success_resumes",
              not sch._state["D1"]["paused"] and len(fake.calls) == 2)

        # 配置变化：暂停状态重新评估
        fake = FakeSync([
            {"status": "failed", "run_id": "h3", "failed_stage": "source_cursor"},
            {"status": "no_change", "run_id": "h4"},
        ])
        sch = make_scheduler(fake, settings_box, store)
        asyncio.run(sch._tick())
        assert sch._state["D1"]["paused"]
        changed = make_settings(schedule={"enabled": True, "interval_seconds": 5})
        changed.datasets[0].scopes  # noqa: B018（保持只读语义）
        settings_box[0] = parse_settings({
            "datasets": [{
                "id": "D1", "corpid": "C1", "scopes": ["R1"],  # 范围变化
                "persist_body": True, "persist_fields": ["text"],
                "source": {"type": "http", "base_url": "http://127.0.0.1/mock"},
            }],
            "schedule": {"enabled": True, "interval_seconds": 5},
        })
        asyncio.run(sch._tick())
        check("scheduler_config_change_resumes",
              not sch._state["D1"]["paused"] and len(fake.calls) == 2)

        # 停用即停
        fake = FakeSync([])
        sch = make_scheduler(fake, settings_box, store)
        fake.stopping = True
        asyncio.run(sch._tick())
        check("scheduler_stopping_no_calls", fake.calls == [])
    finally:
        store.close()


def test_outbound(tmp: Path) -> None:
    store = Store(str(tmp / "out.db"))
    try:
        settings_box = [make_settings(
            schedule={"enabled": True, "interval_seconds": 5, "max_backoff_seconds": 15},
            outbound={"enabled": True, "auto_ack": True,
                      "targets": [{"roomid": "R1", "secret_ref": "WH_R1"}]},
        )]
        posts: list[tuple[str, dict]] = []
        response_box = [(200, '{"errcode":0}')]

        def fake_post(url, payload, timeout):
            posts.append((url, json.loads(payload.decode("utf-8"))))
            return response_box[0]

        sender = OutboundSender(lambda: store, lambda: settings_box[0],
                                lambda ref: "http://127.0.0.1/wh?key=SECRET" if ref == "WH_R1" else None,
                                http_post=fake_post)

        # 合并应答 + 业务逐条 + 白名单外目标失败
        store.enqueue_outbox("m1", "ack", "R1", ACK_TEXT)
        store.enqueue_outbox("m2", "ack", "R1", ACK_TEXT)
        store.enqueue_outbox("q1", "quote", "R1", "商品A 单价 10 元")
        store.enqueue_outbox("x1", "quote", "R3", "不应发送")
        asyncio.run(sender.flush())
        check("outbound_ack_merged_single_post",
              sum(1 for _, p in posts if p["text"]["content"] == ACK_TEXT) == 1)
        check("outbound_business_sent", any(
            p["text"]["content"] == "商品A 单价 10 元" for _, p in posts))
        check("outbound_only_two_posts", len(posts) == 2)
        check("outbound_untargeted_room_failed",
              store.outbox_summary().get("failed") == 1)
        check("outbox_sent_counts", store.outbox_summary().get("sent") == 3)
        check("outbound_url_from_secret_ref",
              all(url == "http://127.0.0.1/wh?key=SECRET" for url, _ in posts))

        # 重放不产生新发送
        store.enqueue_outbox("q1", "quote", "R1", "商品A 单价 10 元")
        asyncio.run(sender.flush())
        check("outbound_replay_no_new_post", len(posts) == 2)

        # 报价/回执明确失败：直接转人工，不套用通用自动重试
        response_box[0] = (200, '{"errcode":40001}')
        store.enqueue_outbox("q2", "quote", "R1", "商品B 单价 20 元")
        before = len(posts)
        asyncio.run(sender.flush())
        q2 = store.get_outbox("q2", "quote", "R1")
        check("outbound_business_failure_not_retried",
              q2["status"] == "failed" and q2["attempts"] == 1)
        asyncio.run(sender.flush())
        check("outbound_failed_business_no_new_post", len(posts) == before + 1)

        # 结果不明（超时）：标 unknown，不再自动重发
        response_box[0] = (None, "")
        store.enqueue_outbox("q3", "quote", "R1", "商品C 单价 30 元")
        before = len(posts)
        asyncio.run(sender.flush())
        check("outbound_timeout_unknown", store.outbox_summary().get("unknown") == 1)
        asyncio.run(sender.flush())
        check("outbound_unknown_not_retried", len(posts) == before + 1)

        # 停机时正在发送的记录恢复为 unknown，重启不得自动重发
        response_box[0] = (200, '{"errcode":0}')
        store.enqueue_outbox("q-restart", "order_receipt", "R1", "合成回执")
        restart_entry = store.get_outbox("q-restart", "order_receipt", "R1")
        store.mark_outbox([restart_entry["id"]], "sending")
        restarted = OutboundSender(lambda: store, lambda: settings_box[0],
                                   lambda ref: "http://127.0.0.1/wh?key=SECRET", http_post=fake_post)
        before = len(posts)

        async def restart_once():
            restarted.start()
            await asyncio.sleep(0)
            restarted.stop()

        asyncio.run(restart_once())
        recovered = store.get_outbox("q-restart", "order_receipt", "R1")
        check("outbound_restart_recovers_sending_unknown", recovered["status"] == "unknown")
        asyncio.run(restarted.flush())
        check("outbound_restart_does_not_replay", len(posts) == before)

        # 停用后不再发送
        settings_box[0] = make_settings(outbound={"enabled": False})
        store.enqueue_outbox("q4", "quote", "R1", "商品D 单价 40 元")
        asyncio.run(sender.flush())
        check("outbound_disabled_no_send", len(posts) == before)
    finally:
        store.close()


def main() -> int:
    with tempfile.TemporaryDirectory(prefix="wecom-sched-out-") as td:
        tmp = Path(td)
        test_config()
        test_store(tmp)
        test_scheduler(tmp)
        test_outbound(tmp)
    failed = [n for n, ok in CHECKS if not ok]
    print(f"\ntotal={len(CHECKS)} passed={len(CHECKS) - len(failed)} failed={len(failed)}")
    if failed:
        print("FAILED:", ", ".join(failed))
        return 1
    print("result: PASS")
    return 0


if __name__ == "__main__":
    sys.exit(main())
