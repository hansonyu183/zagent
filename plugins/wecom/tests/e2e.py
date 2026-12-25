"""wecom 插件端到端验收测试（Testing Decisions 1、2、3、5、6 及评审安全回归）。

外部流程：build.py 构建发布 zip -> 用宿主 archive 工具安全解包 -> PluginTestHost.install 安装
-> 通过 host.call_tool 公开入口调用四个工具 -> 用独立 sqlite 只读连接（mode=ro + query_only）
回读数据库核对记录与进度。断言只针对可观察结果，不绑定内部函数、内部调用次数或具体表名。
数据源为本地 HTTP 模拟企微来源，全部为合成标识与合成正文。

运行方式（需要与宿主一致的 Python 3.11，且可导入 qwenpaw）：
  直接使用 QwenPaw Desktop 自带 Python 运行本文件即可（默认会自动定位本机 channel-runtime/site，
  非默认路径用环境变量 QWENPAW_SITE 指定）。
"""
from __future__ import annotations

import asyncio
import contextlib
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

# ---- 引入宿主包（仅测试侧；插件本体不依赖测试代码） ----
try:
    import qwenpaw  # noqa: F401
except ImportError:
    import site

    candidates = [
        os.environ.get("QWENPAW_SITE", ""),
        r"D:/Program Files/QwenPaw Desktop/binaries/channel-runtime/site",
    ]
    for cand in candidates:
        if cand and Path(cand).is_dir():
            site.addsitedir(cand)
            break

from qwenpaw.plugins.archive import find_plugin_root, safe_extract_zip  # noqa: E402
from qwenpaw.plugins.testing import PluginTestHost  # noqa: E402

sys.path.insert(0, str(HERE))
from mock_source import MockWeComServer  # noqa: E402

DENIED_TEXT = '{"error": "access_denied"}'
TOKEN = "tok-synth-9f8e7d6c5b"  # 合成测试令牌，非真实凭证
TOOLS = ("wecom_sync", "wecom_sync_status", "wecom_search", "wecom_get_messages")
T0 = 1_700_000_000_000
PLUGIN_VERSION = "0.3.0"


# ---------------- 通用辅助 ----------------

@contextlib.contextmanager
def temp_root(prefix: str):
    tmp = tempfile.mkdtemp(prefix=prefix)
    try:
        yield Path(tmp)
    except BaseException:
        shutil.rmtree(tmp, ignore_errors=True)
        raise
    else:
        shutil.rmtree(tmp)  # 正常结束严格清理，若句柄未释放则在此暴露


def _load_build():
    spec = importlib.util.spec_from_file_location("wecom_build", PLUGIN_DIR / "build.py")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def extract_release(zip_path: Path, dest: Path) -> Path:
    dest.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(zip_path, "r") as zf:
        safe_extract_zip(zf, dest)
    return find_plugin_root(dest)


def db_file(root: Path) -> Path:
    p = root / "plugin-data" / "wecom" / "wecom.db"
    if not p.is_file():
        raise AssertionError(f"数据库文件未生成: {p}")
    return p


def ro_query(db_path: Path, sql: str, params=()) -> list[dict]:
    uri = f"file:{db_path.as_posix()}?mode=ro"
    conn = sqlite3.connect(uri, uri=True, timeout=5)
    try:
        conn.row_factory = sqlite3.Row
        conn.execute("PRAGMA query_only = ON")
        return [dict(r) for r in conn.execute(sql, params).fetchall()]
    finally:
        conn.close()


def dump_all(db_path: Path) -> dict[str, list[dict]]:
    tables = ro_query(
        db_path, "SELECT name FROM sqlite_master WHERE type='table' ORDER BY name"
    )
    return {
        t["name"]: sorted(
            ro_query(db_path, f'SELECT * FROM "{t["name"]}"'),
            key=lambda row: json.dumps(row, sort_keys=True, ensure_ascii=False),
        )
        for t in tables
    }


def all_rows(dump: dict[str, list[dict]]) -> list[dict]:
    return [row for rows in dump.values() for row in rows]


def msg_rows(dump: dict[str, list[dict]]) -> list[dict]:
    return [r for r in all_rows(dump) if "msgid" in r and "roomid" in r]


def count_msgids(dump: dict[str, list[dict]], msgid: str, dataset_id: str | None = None) -> int:
    return sum(
        1 for r in msg_rows(dump)
        if r.get("msgid") == msgid and (dataset_id is None or r.get("dataset_id") == dataset_id)
    )


def cursor_of(dump: dict[str, list[dict]], dataset_id: str):
    vals = [
        r["position"] for r in all_rows(dump)
        if r.get("dataset_id") == dataset_id and "position" in r
    ]
    return vals[0] if vals else None


def text_of(res) -> str:
    return "".join(getattr(b, "text", None) or "" for b in res.content)


def data_of(res) -> dict:
    return json.loads(text_of(res))


async def call(host, name: str, args: dict, user_id: str, **kw):
    return await host.call_tool(name, args, user_id=user_id, **kw)


def assert_denied(res):
    assert res.is_error is True, f"拒绝应为 is_error=True，实际: {res}"
    assert text_of(res) == DENIED_TEXT, f"拒绝报文不统一: {text_of(res)}"


def assert_clean(text: str):
    for bad in ("SYNTH-", "sender-user-", TOKEN, "http://", "https://", "127.0.0.1", "wecom.db"):
        assert bad not in text, f"同步/状态/错误输出泄露敏感内容片段: {bad!r}"


def assert_sync_clean(res):
    assert_clean(text_of(res))


def msg(msgid: str, roomid: str, body: str, msgtime: int, sender: str = "sender-user-1",
        version: str = "v1") -> dict:
    return {
        "msgid": msgid,
        "roomid": roomid,
        "msgtime": msgtime,
        "msgtype": "text",
        "seq": msgtime % 100000,
        "version": version,
        "from": sender,
        "text": {"content": body},
    }


def make_ds(ds_id: str, corpid: str, scopes: list[str], base_url: str, **overrides) -> dict:
    d = {
        "id": ds_id,
        "corpid": corpid,
        "scopes": scopes,
        "start_cursor": "",
        "persist_body": True,
        "persist_fields": ["text", "from", "msgtype"],
        "source": {"base_url": base_url, "timeout_seconds": 10},
    }
    d.update(overrides)
    return d


async def install_zip(host: PluginTestHost, zip_path: Path, work: Path, config: dict, replace=False):
    src = extract_release(zip_path, work / ("extract-" + str(time.time_ns())))
    res = await host.install(src, config=config, replace=replace)
    assert res.ok, f"插件安装未激活: {res}"
    assert res.version == PLUGIN_VERSION
    return res


async def tool_unavailable(host: PluginTestHost, name: str, args: dict, user_id: str) -> bool:
    try:
        res = await call(host, name, args, user_id)
        return bool(res.is_error)
    except Exception:
        return True


# ---------------- Scenario 1：Testing 1（去重、跨企业同名、零变更、重放） ----------------

async def scenario_sync_dedup_cross_corp(zip_path: Path, evidence: dict):
    mock = MockWeComServer()
    s1 = mock.state("s1")
    s1.expected_token = TOKEN
    s1.pages = [
        {"items": [
            msg("m-001", "room-1", "SYNTH-ALPHA-one", T0 + 1),
            msg("m-002", "room-2", "SYNTH-ALPHA-two", T0 + 2),
            msg("m-099", "room-outside", "SYNTH-OUT-OF-SCOPE", T0 + 3),
        ]},
        {"items": [
            msg("m-002", "room-2", "SYNTH-ALPHA-two", T0 + 2),
            msg("m-003", "room-1", "SYNTH-ALPHA-three", T0 + 4),
        ]},
    ]
    s2 = mock.state("s2")
    s2.expected_token = TOKEN
    s2.pages = [{"items": [msg("m-001", "room-1", "SYNTH-CORP2-SAME-KEY", T0 + 5, sender="sender-user-2")]}]
    s3 = mock.state("s3")  # 未确认正文落库的数据集
    s3.expected_token = TOKEN
    s3.pages = [{"items": [msg("m-901", "room-9", "SYNTH-BLOCKED", T0 + 9)]}]
    s4 = mock.state("s4")  # 指定用户名单配置非法的数据集
    s4.expected_token = TOKEN
    s4.pages = [{"items": [msg("m-902", "room-9", "SYNTH-SENDER-INVALID", T0 + 10)]}]
    mock.start()

    cfg = {
        "datasets": [
            make_ds("ds-c1", "corp-1", ["room-1", "room-2"], mock.base_url("s1")),
            make_ds("ds-c2", "corp-2", ["room-1"], mock.base_url("s2")),
            make_ds("ds-blocked", "corp-3", ["room-9"], mock.base_url("s3"), persist_body=False),
            make_ds("ds-sender-invalid", "corp-3", ["room-9"], mock.base_url("s4"),
                    sender_ids="not-a-list"),
        ],
        "sync_grants": {"admin-1": ["ds-c1", "ds-c2", "ds-blocked", "ds-sender-invalid"]},
        "read_grants": {"reader-1": [{"dataset_id": "ds-c1", "corpid": "corp-1", "rooms": []}]},
        "source_token": TOKEN,
    }

    try:
        with temp_root("wecom-t1-") as root:
            async with PluginTestHost(root) as host:
                await install_zip(host, zip_path, root / "stage", cfg)
                assert s1.requests == [] and s2.requests == [], "安装/启用不得自动拉取历史数据"

                r1 = await call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1")
                assert r1.is_error is False, text_of(r1)
                d1 = data_of(r1)
                assert (d1["status"], d1["inserted"], d1["updated"], d1["duplicate"]) == (
                    "succeeded", 3, 0, 1
                ), f"首批去重计数不符: {d1}"
                assert d1["run_id"] and d1["failed_stage"] is None and d1["error_code"] is None
                assert_sync_clean(r1)

                dbp = db_file(root)
                dump1 = dump_all(dbp)
                assert count_msgids(dump1, "m-001") == 1
                assert count_msgids(dump1, "m-002") == 1
                assert count_msgids(dump1, "m-003") == 1
                assert count_msgids(dump1, "m-099") == 0, "范围外会话消息不得入库"
                assert len(msg_rows(dump1)) == 3
                assert cursor_of(dump1, "ds-c1") is not None

                # 无新数据 -> 明确返回零变更，原记录不变
                r2 = await call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1")
                d2 = data_of(r2)
                assert d2["status"] == "no_change" and d2["inserted"] == 0 and d2["updated"] == 0, d2
                assert_sync_clean(r2)
                dump2 = dump_all(dbp)
                assert msg_rows(dump2) == msg_rows(dump1), "零变更同步改变了原记录"
                assert cursor_of(dump2, "ds-c1") == cursor_of(dump1, "ds-c1")

                # 来源重放相同记录 -> 新增为零、仍只一份
                s1.pages.append({"items": [
                    msg("m-002", "room-2", "SYNTH-ALPHA-two", T0 + 2),
                    msg("m-003", "room-1", "SYNTH-ALPHA-three", T0 + 4),
                ]})
                r3 = await call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1")
                d3 = data_of(r3)
                assert d3["inserted"] == 0 and d3["duplicate"] == 2, d3
                assert_sync_clean(r3)
                dump3 = dump_all(dbp)
                assert msg_rows(dump3) == msg_rows(dump1)

                # 可变记录按来源版本更新（同键更新原行，不新增记录）
                s1.pages.append({"items": [
                    msg("m-002", "room-2", "SYNTH-ALPHA-two-edited", T0 + 2, version="v2"),
                ]})
                r4 = await call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1")
                d4 = data_of(r4)
                assert d4["inserted"] == 0 and d4["updated"] == 1, d4
                assert_sync_clean(r4)
                dump4 = dump_all(dbp)
                assert len(msg_rows(dump4)) == 3
                row_m2 = [r for r in msg_rows(dump4) if r.get("msgid") == "m-002"][0]
                assert "edited" in row_m2["payload"]

                # 跨企业相同 msgid 不互相覆盖
                rc2 = await call(host, "wecom_sync", {"dataset_id": "ds-c2"}, "admin-1")
                dc2 = data_of(rc2)
                assert dc2["inserted"] == 1, dc2
                assert_sync_clean(rc2)
                dump5 = dump_all(dbp)
                m001_rows = [r for r in msg_rows(dump5) if r.get("msgid") == "m-001"]
                assert len(m001_rows) == 2
                assert {r.get("corpid") for r in m001_rows} == {"corp-1", "corp-2"}
                assert sum(1 for r in msg_rows(dump5) if r.get("corpid") == "corp-2") == 1

                # 未确认正文落库 -> 停止该数据集接入，不拉取不写库
                rb = await call(host, "wecom_sync", {"dataset_id": "ds-blocked"}, "admin-1")
                db_blocked = data_of(rb)
                assert db_blocked["status"] == "blocked"
                assert db_blocked["error_code"] == "body_persistence_unconfirmed"
                assert db_blocked["failed_stage"] == "config"
                assert_sync_clean(rb)
                assert s3.requests == [], "配置受阻的数据集不应请求来源"
                assert count_msgids(dump_all(dbp), "m-901") == 0

                # 指定用户名单非法 -> 阻止误标，不拉取不写库
                rsi = await call(host, "wecom_sync", {"dataset_id": "ds-sender-invalid"}, "admin-1")
                sender_invalid = data_of(rsi)
                assert sender_invalid["status"] == "blocked"
                assert sender_invalid["error_code"] == "sender_ids_invalid"
                assert sender_invalid["failed_stage"] == "config"
                assert_sync_clean(rsi)
                assert s4.requests == [], "名单配置非法的数据集不应请求来源"
                assert count_msgids(dump_all(dbp), "m-902") == 0

                # 状态查询（按运行标识 / 省略 run_id），且不触发同步
                before_reqs = len(s1.requests) + len(s2.requests)
                st1 = await call(host, "wecom_sync_status", {"run_id": d1["run_id"]}, "admin-1")
                st1d = data_of(st1)
                assert st1d["run"]["run_id"] == d1["run_id"]
                assert st1d["run"]["inserted"] == 3 and st1d["run"]["status"] == "succeeded"
                assert_sync_clean(st1)
                st2 = await call(host, "wecom_sync_status", {}, "admin-1")
                assert data_of(st2)["run"]["run_id"] is not None
                assert_sync_clean(st2)
                assert len(s1.requests) + len(s2.requests) == before_reqs, "状态查询触发了拉取"

                # 拒绝结果同样不含敏感片段
                denied = await call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "stranger")
                assert_denied(denied)
                assert_sync_clean(denied)

                evidence["testing1"] = {
                    "result": "pass",
                    "first_sync": {k: d1[k] for k in ("status", "inserted", "updated", "duplicate")},
                    "replay_same_input": {k: d3[k] for k in ("status", "inserted", "duplicate")},
                    "no_change": {k: d2[k] for k in ("status", "inserted", "updated")},
                    "version_update_updated": d4["updated"],
                    "cross_corp_same_msgid_rows": len(m001_rows),
                    "out_of_scope_rows_written": count_msgids(dump1, "m-099"),
                    "unconfirmed_body_blocked": db_blocked["error_code"],
                    "invalid_sender_ids_blocked": sender_invalid["error_code"],
                    "install_auto_fetch_requests": 0,
                    "sync_and_status_output_sanitized": True,
                }
    finally:
        mock.stop()


# ---------------- Scenario 2：Testing 2（批次失败回滚、重启续拉、补充增量） ----------------

async def scenario_fault_restart_resume(zip_path: Path, evidence: dict):
    mock = MockWeComServer()
    s1 = mock.state("s1")
    s1.expected_token = TOKEN
    s1.pages = [
        {"items": [
            msg("m-A", "room-1", "SYNTH-A", T0 + 1),
            msg("m-B", "room-1", "SYNTH-B", T0 + 2),
        ]},
        {"items": [
            msg("m-C", "room-1", "SYNTH-C", T0 + 3),
            # 同批混入非法记录（msgid 为空），使第二批写库中途失败，验证整批回滚
            msg(None, "room-1", "SYNTH-BAD", T0 + 4),
        ]},
    ]
    mock.start()
    cfg = {
        "datasets": [make_ds("ds-c1", "corp-1", ["room-1"], mock.base_url("s1"))],
        "sync_grants": {"admin-1": ["ds-c1"]},
        "read_grants": {"reader-1": [{"dataset_id": "ds-c1", "corpid": "corp-1", "rooms": []}]},
        "source_token": TOKEN,
    }

    try:
        with temp_root("wecom-t2-") as root:
            dbp = root / "plugin-data" / "wecom" / "wecom.db"

            async with PluginTestHost(root) as host1:
                await install_zip(host1, zip_path, root / "stage1", cfg)
                r1 = await call(host1, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1")
                d1 = data_of(r1)
                assert d1["status"] == "partial", f"首批成功、次批失败应为部分完成: {d1}"
                assert d1["failed_stage"] == "persist" and d1["error_code"] == "persist_failed", d1
                assert d1["inserted"] == 2 and d1["hint"], d1
                assert_sync_clean(r1)

                dump1 = dump_all(dbp)
                assert count_msgids(dump1, "m-A") == 1 and count_msgids(dump1, "m-B") == 1
                assert count_msgids(dump1, "m-C") == 0, "失败批次中的合法行也不得越过失败部分提交"
                assert len(msg_rows(dump1)) == 2
                pos_after_partial = cursor_of(dump1, "ds-c1")
                assert pos_after_partial is not None

                st1 = await call(
                    host1, "wecom_sync_status", {"run_id": d1["run_id"]}, "admin-1"
                )
                assert data_of(st1)["run"]["failed_stage"] == "persist"
                assert_sync_clean(st1)

            # 宿主完全关闭后重启，使用同一 root 验证持久化恢复
            s1.pages[1] = {"items": [msg("m-C", "room-1", "SYNTH-C", T0 + 3)]}
            s1.requests.clear()

            async with PluginTestHost(root) as host2:
                await install_zip(host2, zip_path, root / "stage2", cfg, replace=True)
                # 重启后已提交数据仍在，且来源游标未因重启丢失
                dump_re = dump_all(dbp)
                assert len(msg_rows(dump_re)) == 2
                assert cursor_of(dump_re, "ds-c1") == pos_after_partial

                r2 = await call(host2, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1")
                d2 = data_of(r2)
                assert d2["status"] == "succeeded" and d2["inserted"] == 1 and d2["updated"] == 0, d2
                assert_sync_clean(r2)
                assert s1.requests[0]["cursor"] == pos_after_partial, (
                    f"重启后未从已提交位置续拉: {s1.requests}"
                )
                dump2 = dump_all(dbp)
                assert count_msgids(dump2, "m-A") == 1
                assert count_msgids(dump2, "m-B") == 1
                assert count_msgids(dump2, "m-C") == 1
                assert len(msg_rows(dump2)) == 3

                # 再补充 D，验证后续增量可见
                s1.pages.append({"items": [msg("m-D", "room-1", "SYNTH-D", T0 + 5)]})
                r3 = await call(host2, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1")
                d3 = data_of(r3)
                assert d3["inserted"] == 1 and d3["status"] == "succeeded", d3
                assert_sync_clean(r3)
                assert len(msg_rows(dump_all(dbp))) == 4

            evidence["testing2"] = {
                "result": "pass",
                "fault_batch_status": d1["status"],
                "fault_stage_and_code": [d1["failed_stage"], d1["error_code"]],
                "rows_after_failed_batch": 2,
                "cursor_unchanged_by_failed_batch": True,
                "after_restart_new_inserts": d2["inserted"],
                "resumed_from_committed_position": True,
                "rows_after_resume": len(msg_rows(dump2)),
                "later_increment_D_added": d3["inserted"],
            }
    finally:
        mock.stop()


# ---------------- Scenario 3：Testing 3（权限与生命周期） ----------------

async def scenario_authz_lifecycle(zip_path: Path, evidence: dict):
    # 3a. 缺少配置
    mock0 = MockWeComServer()
    mock0.start()
    try:
        with temp_root("wecom-t3a-") as root:
            async with PluginTestHost(root) as host:
                await host.install(extract_release(zip_path, root / "stage"), config={})
                # 缺少 datasets 配置，但配置了同步授权账号
                upd = await host.update_config("wecom", {
                    "datasets": [], "sync_grants": {"admin-1": ["ds-c1"]},
                    "read_grants": {}, "source_token": TOKEN,
                })
                assert upd.ok, f"update_config 失败: {upd}"
                r = await call(host, "wecom_sync", {}, "admin-1")
                assert r.is_error is True, text_of(r)
                assert data_of(r)["error_code"] == "datasets_not_configured"
                assert_sync_clean(r)
                s = await call(host, "wecom_search", {"keyword": "x"}, "reader-1")
                assert_denied(s)
                g = await call(host, "wecom_get_messages", {"roomid": "room-1"}, "reader-1")
                assert_denied(g)
                dbp = root / "plugin-data" / "wecom" / "wecom.db"
                assert len(msg_rows(dump_all(dbp))) == 0
    finally:
        mock0.stop()

    # 3b. 来源撤权（中途撤权保留已提交批次）、旧位置不可用、并发 busy、停用/启用
    mock = MockWeComServer()
    s1 = mock.state("s1")
    s1.expected_token = TOKEN
    s1.pages = [{"items": [msg("m-1", "room-1", "SYNTH-one", T0 + 1)]}]
    mock.start()
    cfg = {
        "datasets": [make_ds("ds-c1", "corp-1", ["room-1"], mock.base_url("s1"))],
        "sync_grants": {"admin-1": ["ds-c1"]},
        "read_grants": {"reader-1": [{"dataset_id": "ds-c1", "corpid": "corp-1", "rooms": []}]},
        "source_token": TOKEN,
    }
    busy_observed = False
    try:
        with temp_root("wecom-t3b-") as root:
            dbp = root / "plugin-data" / "wecom" / "wecom.db"
            async with PluginTestHost(root) as host:
                await install_zip(host, zip_path, root / "stage", cfg)
                # 模拟管理员在宿主保存插件配置（install(config=...) 仅作运行时初值，
                # update_config 才会写入宿主 config.plugins，供 set_enabled 重新启用恢复）
                saved = await host.update_config("wecom", cfg)
                assert saved.ok, f"保存插件配置失败: {saved}"
                import threading
                t_event = threading.Event()
                s1.hold_event = t_event
                s1.hold_cursors.add("")

                task1 = asyncio.create_task(call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1"))
                deadline = time.monotonic() + 5
                while len(s1.requests) == 0 and time.monotonic() < deadline:
                    await asyncio.sleep(0.05)
                assert len(s1.requests) >= 1, "首个同步任务未到达模拟源"
                r_busy = await call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1")
                d_busy = data_of(r_busy)
                assert d_busy["status"] == "busy", f"并发重复触发应返回 busy: {d_busy}"
                assert_sync_clean(r_busy)
                busy_observed = True
                t_event.set()
                s1.hold_event = None
                s1.hold_cursors.clear()
                r_first = await asyncio.wait_for(task1, timeout=10)
                assert data_of(r_first)["status"] == "succeeded", text_of(r_first)
                assert_sync_clean(r_first)
                assert count_msgids(dump_all(dbp), "m-1") == 1

                # 来源中途撤权：第 1 页正常提交 m-2，第 2 页触发 401 停止拉取
                s1.pages.append({"items": [msg("m-2", "room-1", "SYNTH-two", T0 + 2)]})
                s1.pages.append({"items": [msg("m-3", "room-1", "SYNTH-three", T0 + 3)]})
                s1.auth_revoke_at_index.add(2)
                r_auth = await call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1")
                d_auth = data_of(r_auth)
                assert d_auth["status"] == "partial" and d_auth["error_code"] == "source_auth_failed", d_auth
                assert d_auth["failed_stage"] == "source_auth"
                assert_sync_clean(r_auth)
                dump_auth = dump_all(dbp)
                assert count_msgids(dump_auth, "m-2") == 1 and count_msgids(dump_auth, "m-3") == 0
                pos_auth = cursor_of(dump_auth, "ds-c1")

                # 持续撤权时下一次请求即停，不再继续拉取后续页
                s1.auth_revoked = True
                s1.requests.clear()
                r_rev = await call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1")
                d_rev = data_of(r_rev)
                assert d_rev["status"] == "failed" and d_rev["error_code"] == "source_auth_failed", d_rev
                assert_sync_clean(r_rev)
                assert len(s1.requests) == 1, "来源撤权后仍继续拉取"
                assert cursor_of(dump_all(dbp), "ds-c1") == pos_auth

                # 恢复授权后续拉补齐 m-3
                s1.auth_revoked = False
                s1.auth_revoke_at_index.clear()
                r_reauth = await call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1")
                assert data_of(r_reauth)["inserted"] == 1, text_of(r_reauth)
                assert_sync_clean(r_reauth)
                assert count_msgids(dump_all(dbp), "m-3") == 1

                # 旧位置不可用（409）：明确报告，禁止静默跳到最新
                s1.pages.append({"items": [msg("m-4-newest", "room-1", "SYNTH-four", T0 + 4)]})
                # 用陈旧游标键测试：构造新 scope 或直接把当前游标列入 rejected_cursors
                cur_now = cursor_of(dump_all(dbp), "ds-c1")
                s1.rejected_cursors.add(cur_now)
                s1.requests.clear()
                r_cur = await call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1")
                d_cur = data_of(r_cur)
                assert d_cur["status"] == "failed" and d_cur["error_code"] == "cursor_unavailable", d_cur
                assert d_cur["failed_stage"] == "source_cursor"
                assert_sync_clean(r_cur)
                assert len(s1.requests) == 1
                dump_cur = dump_all(dbp)
                assert count_msgids(dump_cur, "m-4-newest") == 0, "游标不可用时不允许静默跳到最新"
                assert cursor_of(dump_cur, "ds-c1") == cur_now
                s1.rejected_cursors.clear()

                # 停用插件：四个入口全部不可用、不再接受新任务、已保存数据仍可独立核对
                req_count_before_disable = len(s1.requests)
                dis = await host.set_enabled("wecom", False)
                assert dis.ok, f"停用失败: {dis}"
                snap_disabled = dump_all(dbp)
                for name, a in [
                    ("wecom_sync", {"dataset_id": "ds-c1"}),
                    ("wecom_sync_status", {}),
                    ("wecom_search", {"keyword": "SYNTH"}),
                    ("wecom_get_messages", {"roomid": "room-1"}),
                ]:
                    assert await tool_unavailable(host, name, a, "admin-1" if "sync" in name else "reader-1"), (
                        f"停用后 {name} 仍可调用"
                    )
                dump_after_disable = dump_all(dbp)
                assert msg_rows(dump_after_disable) == msg_rows(snap_disabled)
                assert cursor_of(dump_after_disable, "ds-c1") == cur_now
                assert len(s1.requests) == req_count_before_disable, "停用后仍向来源发起拉取"
                data_intact = {
                    mid: count_msgids(dump_after_disable, mid)
                    for mid in ("m-1", "m-2", "m-3")
                }

                # 重新启用：仍从持久化游标继续
                en = await host.set_enabled("wecom", True)
                assert en.ok, f"重新启用失败: {en}"
                r_after_en = await call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-1")
                d_after_en = data_of(r_after_en)
                assert d_after_en["inserted"] == 1 and d_after_en["status"] == "succeeded", d_after_en
                assert_sync_clean(r_after_en)
                assert count_msgids(dump_all(dbp), "m-4-newest") == 1

            evidence["testing3"] = {
                "result": "pass",
                "missing_config_error_code": "datasets_not_configured",
                "concurrent_second_status": "busy",
                "auth_revoked_mid_run_status": d_auth["status"],
                "auth_revoked_error_code": d_auth["error_code"],
                "auth_revoked_committed_rows_kept": True,
                "auth_revoked_further_fetch_stopped_after_1_request": True,
                "cursor_unavailable_code": d_cur["error_code"],
                "cursor_unavailable_did_not_jump_latest": True,
                "disabled_four_tools_unavailable": True,
                "disabled_data_intact_counts": data_intact,
                "reenabled_resume_inserted": d_after_en["inserted"],
            }
    finally:
        mock.stop()


# ---------------- Scenario 4：Testing 5（搜索与上下文、离线只读） ----------------

async def scenario_search_and_context(zip_path: Path, evidence: dict):
    mock = MockWeComServer()
    s1 = mock.state("s1")
    s1.pages = [{"items": [
        msg("m-100", "room-1", "SYNTH-ALPHA c1r1-0", T0 - 100),
        msg("m-101", "room-1", "SYNTH-ALPHA c1r1-1", T0),
        msg("m-102", "room-1", "SYNTH-ALPHA c1r1-2", T0),
        msg("m-103", "room-1", "SYNTH-BETA c1r1-3", T0 + 100, sender="sender-user-2"),
        msg("m-104", "room-1", "SYNTH-ALPHA c1r1-4", T0 + 200),
        msg("m-108", "room-1", "SYNTH-GAMMA tail", T0 + 300),
        msg("m-105", "room-2", "SYNTH-ALPHA c1r2-1", T0),
        msg("m-106", "room-2", "SYNTH-BETA c1r2-2", T0 + 50),
    ], "has_more": False}]
    s2 = mock.state("s2")
    s2.pages = [{"items": [
        msg("m-201", "room-a", "SYNTH-ALPHA c2ra-1", T0, sender="sender-user-2"),
        msg("m-202", "room-a", "SYNTH-ALPHA c2ra-2", T0, sender="sender-user-2"),
        msg("m-203", "room-b", "SYNTH-ALPHA c2rb-1", T0 + 1, sender="sender-user-3"),
    ], "has_more": False}]
    mock.start()

    cfg = {
        "datasets": [
            make_ds("ds-c1", "corp-1", ["room-1", "room-2"], mock.base_url("s1"),
                    sender_ids=["sender-user-1"], persist_fields=["text"]),
            make_ds("ds-c2", "corp-2", ["room-a", "room-b"], mock.base_url("s2")),
        ],
        "sync_grants": {"admin-1": ["ds-c1", "ds-c2"]},
        "read_grants": {
            "reader-all": [
                {"dataset_id": "ds-c1", "corpid": "corp-1", "rooms": []},
                {"dataset_id": "ds-c2", "corpid": "corp-2", "rooms": []},
            ],
            "reader-r1": [
                {"dataset_id": "ds-c1", "corpid": "corp-1", "rooms": ["room-1"]},
            ],
        },
        "source_token": TOKEN,
    }
    try:
        with temp_root("wecom-t5-") as root:
            dbp = root / "plugin-data" / "wecom" / "wecom.db"
            async with PluginTestHost(root) as host:
                await install_zip(host, zip_path, root / "stage", cfg)
                for ds_id in ("ds-c1", "ds-c2"):
                    sr = await call(host, "wecom_sync", {"dataset_id": ds_id}, "admin-1")
                    assert data_of(sr)["status"] == "succeeded"

                # 指定用户分类：全部消息仍入库，只增加非敏感分类元数据
                selected = data_of(await call(host, "wecom_search", {
                    "sender_group": "selected", "page_size": 50,
                }, "reader-all"))
                assert len(selected["items"]) == 7, selected
                assert all(i["sender_group"] == "selected" for i in selected["items"])
                others = data_of(await call(host, "wecom_search", {
                    "sender_group": "other", "page_size": 50,
                }, "reader-all"))
                assert len(others["items"]) == 4, others
                assert all(i["sender_group"] == "other" for i in others["items"])
                unknown = data_of(await call(host, "wecom_search", {
                    "sender_group": "unknown", "page_size": 50,
                }, "reader-all"))
                assert unknown["items"] == []
                all_rows = data_of(await call(host, "wecom_search", {
                    "page_size": 50,
                }, "reader-all"))
                assert len(all_rows["items"]) == 11
                for row in msg_rows(dump_all(dbp)):
                    if row["dataset_id"] == "ds-c1":
                        assert "from" not in json.loads(row["payload"])

                # 分类筛选进入分页指纹，旧游标不得跨分类复用
                selected_page = data_of(await call(host, "wecom_search", {
                    "sender_group": "selected", "page_size": 1,
                }, "reader-all"))
                assert selected_page["next_cursor"]
                assert_denied(await call(host, "wecom_search", {
                    "sender_group": "other", "page_size": 1,
                    "cursor": selected_page["next_cursor"],
                }, "reader-all"))

                # 会话读取与锚点上下文同样只返回指定分类
                selected_messages = data_of(await call(host, "wecom_get_messages", {
                    "roomid": "room-1", "sender_group": "selected", "page_size": 50,
                }, "reader-all"))
                assert len(selected_messages["items"]) == 5
                assert all(i["sender_group"] == "selected" for i in selected_messages["items"])
                selected_context = data_of(await call(host, "wecom_get_messages", {
                    "roomid": "room-1", "sender_group": "selected",
                    "anchor_msgid": "m-102", "context_before": 2, "context_after": 1,
                }, "reader-all"))
                assert [i["msgid"] for i in selected_context["items"]] == [
                    "m-100", "m-101", "m-102", "m-104",
                ]
                assert_denied(await call(host, "wecom_get_messages", {
                    "roomid": "room-1", "sender_group": "selected", "anchor_msgid": "m-103",
                }, "reader-all"))

                # 组合筛选：关键词 + 时间段 + 企业
                c1 = await call(host, "wecom_search", {
                    "keyword": "SYNTH-ALPHA", "start": T0, "end": T0, "corpid": "corp-1",
                }, "reader-all")
                assert c1.is_error is False
                c1d = data_of(c1)
                assert [i["msgid"] for i in c1d["items"]] == ["m-101", "m-102", "m-105"], c1d
                for item in c1d["items"]:
                    assert set(item) >= {"corpid", "roomid", "msgid", "msgtime", "summary"}
                    assert item["corpid"] == "corp-1" and item["msgtime"] == T0

                # 组合筛选：指定会话 room-a
                c2 = data_of(await call(host, "wecom_search", {
                    "keyword": "ALPHA", "roomid": "room-a",
                }, "reader-all"))
                assert [i["msgid"] for i in c2["items"]] == ["m-201", "m-202"], c2

                # 空结果
                empty = data_of(await call(host, "wecom_search", {
                    "keyword": "SYNTH-NO-MATCH-KEY-999",
                }, "reader-all"))
                assert empty["items"] == [] and empty["next_cursor"] is None

                # 分页无重漏（跨两个企业、同关键词同时间戳）
                async def collect_search(extra):
                    ids, pages = [], 0
                    cur = None
                    while True:
                        args = dict(extra, page_size=3)
                        if cur:
                            args["cursor"] = cur
                        res = await call(host, "wecom_search", args, "reader-all")
                        assert res.is_error is False
                        body = data_of(res)
                        pages += 1
                        for it in body["items"]:
                            ids.append((it["msgtime"], it["msgid"]))
                        cur = body["next_cursor"]
                        if not cur:
                            break
                        assert pages < 50
                    return ids, pages

                paged_keys, page_count = await collect_search({"keyword": "SYNTH-ALPHA"})
                full_res = data_of(await call(host, "wecom_search", {
                    "keyword": "SYNTH-ALPHA", "page_size": 50,
                }, "reader-all"))
                full_keys = [(i["msgtime"], i["msgid"]) for i in full_res["items"]]
                assert len(paged_keys) == len(set(paged_keys)) == 8, paged_keys
                assert paged_keys == full_keys and page_count == 3

                # 从命中消息定位前后文，并与独立只读库中的顺序与正文比对
                room1_db = sorted(
                    [r for r in msg_rows(dump_all(dbp)) if r.get("roomid") == "room-1"],
                    key=lambda r: (r["msgtime"], r["msgid"]),
                )
                room1_ids = [r["msgid"] for r in room1_db]
                anchor_idx = room1_ids.index("m-102")
                ctx = data_of(await call(host, "wecom_get_messages", {
                    "roomid": "room-1", "anchor_msgid": "m-102",
                    "context_before": 2, "context_after": 1,
                }, "reader-all"))
                expected_slice = room1_ids[max(0, anchor_idx - 2): anchor_idx + 2]
                got_ids = [i["msgid"] for i in ctx["items"]]
                assert got_ids == expected_slice, f"上下文窗口不符: {got_ids} != {expected_slice}"
                payload_by_id = {
                    r["msgid"]: json.loads(r["payload"]) for r in room1_db
                }
                for item in ctx["items"]:
                    assert item["roomid"] == "room-1"
                    assert item["fields"].get("text") == payload_by_id[item["msgid"]]["text"], (
                        "正文与库中记录不一致"
                    )
                    assert set(item["fields"]).issubset({"text"}), "返回了未授权可见字段"

                # get_messages 分页（无锚点按时间翻页）无重漏
                gm_ids, gm_cur, gm_pages = [], None, 0
                while True:
                    args = {"roomid": "room-1", "page_size": 2}
                    if gm_cur:
                        args["cursor"] = gm_cur
                    res = data_of(await call(host, "wecom_get_messages", args, "reader-all"))
                    gm_pages += 1
                    gm_ids.extend(i["msgid"] for i in res["items"])
                    gm_cur = res["next_cursor"]
                    if not gm_cur:
                        break
                    assert gm_pages < 20
                assert gm_ids == room1_ids, f"会话分页与库中不一致: {gm_ids}"

                # 断开模拟来源后仍可查询，且查询不写业务数据、不推进同步进度
                before_queries = dump_all(dbp)
                mock.stop()

                off_c = data_of(await call(host, "wecom_search", {
                    "keyword": "SYNTH-ALPHA", "start": T0, "end": T0, "corpid": "corp-1",
                }, "reader-all"))
                assert [i["msgid"] for i in off_c["items"]] == ["m-101", "m-102", "m-105"]
                off_ctx = data_of(await call(host, "wecom_get_messages", {
                    "roomid": "room-1", "anchor_msgid": "m-102",
                    "context_before": 2, "context_after": 1,
                }, "reader-all"))
                assert [i["msgid"] for i in off_ctx["items"]] == expected_slice

                # 跨会话锚点（reader-r1 仅可读 room-1，m-105 属于 room-2）统一拒绝
                cross_anchor = await call(host, "wecom_get_messages", {
                    "roomid": "room-1", "anchor_msgid": "m-105",
                }, "reader-r1")
                nonexist_anchor = await call(host, "wecom_get_messages", {
                    "roomid": "room-1", "anchor_msgid": "m-not-exist",
                }, "reader-r1")
                cross_room = await call(host, "wecom_search", {
                    "roomid": "room-2",
                }, "reader-r1")
                assert_denied(cross_anchor)
                assert text_of(nonexist_anchor) == text_of(cross_anchor)
                assert text_of(cross_room) == text_of(cross_anchor)

                after_queries = dump_all(dbp)
                assert before_queries == after_queries, "只读查询修改了数据库或同步进度"

            evidence["testing5"] = {
                "result": "pass",
                "sender_group_selected_hits": len(selected["items"]),
                "sender_group_other_hits": len(others["items"]),
                "sender_group_unknown_hits": len(unknown["items"]),
                "sender_group_cursor_cross_filter_denied": True,
                "sender_group_context_filtered": True,
                "sender_group_does_not_require_from_payload": True,
                "combined_filter_hits": 3,
                "room_filter_hits": 2,
                "empty_result_items": 0,
                "paged_total_items": len(paged_keys),
                "paged_pages": page_count,
                "pagination_no_dup_no_gap_and_ordered": True,
                "anchor_context_window_matches_db": got_ids == expected_slice,
                "context_body_matches_db": True,
                "offline_after_source_stop_query_ok": True,
                "readonly_queries_db_snapshot_unchanged": True,
            }
    finally:
        mock.stop()


# ---------------- Scenario 5：Testing 6（角色隔离、游标安全、撤权、停用） ----------------

async def scenario_role_isolation(zip_path: Path, evidence: dict):
    mock = MockWeComServer()
    s1 = mock.state("s1")
    s1.pages = [{"items": [
        msg("m-11", "room-1", "SYNTH-ALPHA a1", T0 + 1),
        msg("m-12", "room-1", "SYNTH-ALPHA a2", T0 + 2),
        msg("m-13", "room-1", "SYNTH-ALPHA a3", T0 + 3),
        msg("m-21", "room-2", "SYNTH-ALPHA b1", T0 + 4),
        msg("m-22", "room-2", "SYNTH-ALPHA b2", T0 + 5),
    ], "has_more": False}]
    mock.start()

    base_cfg = {
        "datasets": [make_ds("ds-c1", "corp-1", ["room-1", "room-2"], mock.base_url("s1"))],
        "sync_grants": {"admin-only": ["ds-c1"]},
        "read_grants": {
            "reader-only": [{"dataset_id": "ds-c1", "corpid": "corp-1", "rooms": ["room-1"]}],
            "reader-a": [{"dataset_id": "ds-c1", "corpid": "corp-1", "rooms": ["room-1", "room-2"]}],
            "reader-b": [{"dataset_id": "ds-c1", "corpid": "corp-1", "rooms": ["room-1", "room-2"]}],
            "reader-narrow": [{"dataset_id": "ds-c1", "corpid": "corp-1", "rooms": ["room-1", "room-2"]}],
        },
        "source_token": TOKEN,
    }
    try:
        with temp_root("wecom-t6-") as root:
            dbp = root / "plugin-data" / "wecom" / "wecom.db"
            async with PluginTestHost(root) as host:
                await install_zip(host, zip_path, root / "stage", base_cfg)
                seed = await call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "admin-only")
                seed_d = data_of(seed)
                assert seed_d["status"] == "succeeded"
                run_id = seed_d["run_id"]

                # 仅有管理权：能同步与查状态，不能读消息
                st_exp = await call(host, "wecom_sync_status", {"run_id": run_id}, "admin-only")
                assert data_of(st_exp)["run"]["run_id"] == run_id
                st_last = await call(host, "wecom_sync_status", {}, "admin-only")
                assert data_of(st_last)["run"]["run_id"] is not None
                assert_denied(await call(host, "wecom_search", {}, "admin-only"))
                assert_denied(await call(host, "wecom_get_messages", {"roomid": "room-1"}, "admin-only"))

                # 仅有阅读权：能搜索与读消息，不能同步或查运行状态
                ro_s = await call(host, "wecom_search", {"roomid": "room-1"}, "reader-only")
                assert ro_s.is_error is False and len(data_of(ro_s)["items"]) == 3
                ro_g = await call(host, "wecom_get_messages", {"roomid": "room-1"}, "reader-only")
                assert ro_g.is_error is False and len(data_of(ro_g)["items"]) == 3
                snap_before_ro_deny = dump_all(dbp)
                assert_denied(await call(host, "wecom_sync", {}, "reader-only"))
                assert_denied(await call(host, "wecom_sync", {"dataset_id": "ds-c1"}, "reader-only"))
                assert_denied(await call(host, "wecom_sync_status", {}, "reader-only"))
                assert_denied(await call(host, "wecom_sync_status", {"run_id": run_id}, "reader-only"))
                assert dump_all(dbp) == snap_before_ro_deny, "越权同步被拒绝后仍改动了数据库"

                # 身份缺失四个工具全部拒绝
                for name, args in [
                    ("wecom_sync", {}), ("wecom_sync_status", {}),
                    ("wecom_search", {}), ("wecom_get_messages", {"roomid": "room-1"}),
                ]:
                    assert_denied(await call(host, name, args, ""))

                # 跨会话、越界 roomid、越界 corpid、跨会话锚点、伪造身份统一不泄露
                r1_out_room = await call(host, "wecom_search", {"roomid": "room-2"}, "reader-only")
                r1_out_corp = await call(host, "wecom_search", {"corpid": "corp-other"}, "reader-only")
                r1_ghost_room = await call(host, "wecom_search", {"roomid": "room-ghost"}, "reader-only")
                r1_cross_anchor = await call(host, "wecom_get_messages", {
                    "roomid": "room-1", "anchor_msgid": "m-21",
                }, "reader-only")
                for res in (r1_out_room, r1_out_corp, r1_ghost_room, r1_cross_anchor):
                    assert_denied(res)
                    assert text_of(res) == text_of(r1_out_room)

                # 参数伪造身份/连接串：被 schema 或参数白名单拒绝，不泄露数据也不触发外部请求
                forged_rejected = 0
                reqs_before = len(s1.requests)
                for name, args in [
                    ("wecom_search", {"user_id": "admin-only", "roomid": "room-2"}),
                    ("wecom_search", {"user_id": "admin-only"}),
                    ("wecom_sync", {"dataset_id": "ds-c1", "source_token": "forged"}),
                    ("wecom_sync", {"dataset_id": "ds-c1", "base_url": "http://evil.invalid"}),
                ]:
                    uid = "reader-only" if name == "wecom_search" else "admin-only"
                    try:
                        res = await call(host, name, args, uid)
                        if res.is_error:
                            forged_rejected += 1
                    except Exception:
                        forged_rejected += 1
                assert forged_rejected == 4
                assert len(s1.requests) == reqs_before, "伪造参数触发了来源请求"

                # 复用他人游标与篡改筛选条件
                own_p1 = data_of(await call(host, "wecom_search", {
                    "roomid": "room-1", "page_size": 1,
                }, "reader-a"))
                cur_a = own_p1["next_cursor"]
                assert cur_a
                reuse_other = await call(host, "wecom_search", {
                    "roomid": "room-1", "page_size": 1, "cursor": cur_a,
                }, "reader-b")
                assert_denied(reuse_other)
                change_filter = await call(host, "wecom_search", {
                    "roomid": "room-1", "page_size": 1, "keyword": "SYNTH-other", "cursor": cur_a,
                }, "reader-a")
                assert_denied(change_filter)

                # 撤权/收窄权限后旧游标与旧访问均失效（经宿主 update_config 公开配置入口）
                narrow_p1 = data_of(await call(host, "wecom_search", {
                    "page_size": 1,
                }, "reader-narrow"))
                cur_narrow = narrow_p1["next_cursor"]
                assert cur_narrow
                cfg2 = json.loads(json.dumps(base_cfg))
                del cfg2["read_grants"]["reader-a"]
                cfg2["read_grants"]["reader-narrow"][0]["rooms"] = ["room-2"]
                cfg2["sync_grants"]["admin-only"] = []  # 收回同步权但保留键结构
                upd = await host.update_config("wecom", cfg2)
                assert upd.ok, f"撤权配置更新失败: {upd}"

                # 被完全移除阅读权的账号：旧游标翻页与直接查询均拒绝
                assert_denied(await call(host, "wecom_search", {
                    "roomid": "room-1", "page_size": 1, "cursor": cur_a,
                }, "reader-a"))
                assert_denied(await call(host, "wecom_search", {}, "reader-a"))
                # 被收窄范围的用户：旧游标因范围指纹变化而失效，越界 room-1 也拒绝
                assert_denied(await call(host, "wecom_search", {
                    "page_size": 1, "cursor": cur_narrow,
                }, "reader-narrow"))
                assert_denied(await call(host, "wecom_search", {"roomid": "room-1"}, "reader-narrow"))
                ok_narrowed = await call(host, "wecom_search", {"roomid": "room-2"}, "reader-narrow")
                assert ok_narrowed.is_error is False
                # 收回同步权后状态查看也拒绝（无任何同步授权范围）
                assert_denied(await call(host, "wecom_sync_status", {}, "admin-only"))

                # 停用插件后四个入口均不可用
                dis = await host.set_enabled("wecom", False)
                assert dis.ok
                for name, args, uid in [
                    ("wecom_sync", {}, "admin-only"),
                    ("wecom_sync_status", {}, "admin-only"),
                    ("wecom_search", {}, "reader-b"),
                    ("wecom_get_messages", {"roomid": "room-1"}, "reader-b"),
                ]:
                    assert await tool_unavailable(host, name, args, uid), f"停用后 {name} 仍可用"
                assert len(msg_rows(dump_all(dbp))) == 5

            evidence["testing6"] = {
                "result": "pass",
                "admin_only_cannot_read_and_can_sync_status": True,
                "reader_only_cannot_sync_or_status": True,
                "missing_identity_denied_all_4": True,
                "out_of_scope_and_cross_anchor_uniform_denied_text": True,
                "forged_identity_or_conn_args_rejected_count": forged_rejected,
                "reuse_other_cursor_denied": True,
                "change_filter_cursor_denied": True,
                "revoked_user_old_cursor_denied": True,
                "narrowed_scope_old_cursor_denied_via_update_config": True,
                "disabled_all_four_tools_unavailable": True,
            }
    finally:
        mock.stop()


# ---------------- Scenario 6：Testing 7（评审安全与分页回归） ----------------

async def scenario_review_security_regressions(zip_path: Path, evidence: dict):
    mock = MockWeComServer()
    pages = {
        "hidden": [msg("m-hidden", "room-hidden", "SYNTH-HIDDEN-BODY", T0,
                       sender="sender-visible")],
        "visible": [msg("m-visible", "room-visible", "SYNTH-VISIBLE-BODY", T0 + 1)],
        "page1": [msg("m-shared", "room-shared", "SYNTH-PAGE-1", T0 + 2)],
        "page2": [msg("m-shared", "room-shared", "SYNTH-PAGE-2", T0 + 2)],
    }
    for source_id, records in pages.items():
        state = mock.state(source_id)
        state.expected_token = TOKEN
        state.pages = [{"items": records, "has_more": False}]
    mock.start()

    cfg = {
        "datasets": [
            make_ds("ds-hidden", "corp-hidden", ["room-hidden"], mock.base_url("hidden"),
                    persist_fields=["text", "from"], visible_fields=["from"]),
            make_ds("ds-visible", "corp-visible", ["room-visible", "room-other"],
                    mock.base_url("visible"), visible_fields=["text"]),
            make_ds("ds-page-1", "corp-page-1", ["room-shared"], mock.base_url("page1")),
            make_ds("ds-page-2", "corp-page-2", ["room-shared"], mock.base_url("page2")),
        ],
        "sync_grants": {"admin-1": ["ds-hidden", "ds-visible", "ds-page-1", "ds-page-2"]},
        "read_grants": {
            "reader-hidden": [
                {"dataset_id": "ds-hidden", "corpid": "corp-hidden", "rooms": []},
            ],
            "reader-all": [
                {"dataset_id": "ds-visible", "corpid": "corp-visible", "rooms": []},
            ],
            "reader-one": [
                {"dataset_id": "ds-visible", "corpid": "corp-visible", "rooms": ["room-visible"]},
            ],
            "reader-pages": [
                {"dataset_id": "ds-page-1", "corpid": "corp-page-1", "rooms": []},
                {"dataset_id": "ds-page-2", "corpid": "corp-page-2", "rooms": []},
            ],
            "invalid-string": [
                {"dataset_id": "ds-visible", "corpid": "corp-visible", "rooms": "room-visible"},
            ],
            "invalid-missing": [
                {"dataset_id": "ds-visible", "corpid": "corp-visible"},
            ],
            "invalid-item": [
                {"dataset_id": "ds-visible", "corpid": "corp-visible", "rooms": ["room-visible", 7]},
            ],
        },
        "source_token": TOKEN,
    }
    try:
        with temp_root("wecom-t7-") as root:
            dbp = root / "plugin-data" / "wecom" / "wecom.db"
            async with PluginTestHost(root) as host:
                await install_zip(host, zip_path, root / "stage", cfg)
                for ds_id in ("ds-hidden", "ds-visible", "ds-page-1", "ds-page-2"):
                    result = await call(host, "wecom_sync", {"dataset_id": ds_id}, "admin-1")
                    assert data_of(result)["status"] == "succeeded"

                # 隐藏正文既不能命中，也不能经其他字段命中后从摘要泄露
                hidden = data_of(await call(host, "wecom_search", {
                    "keyword": "SYNTH-HIDDEN-BODY",
                }, "reader-hidden"))
                assert hidden["items"] == []
                by_sender = data_of(await call(host, "wecom_search", {
                    "keyword": "sender-visible",
                }, "reader-hidden"))
                assert len(by_sender["items"]) == 1
                assert "SYNTH-HIDDEN-BODY" not in by_sender["items"][0]["summary"]
                hidden_messages = data_of(await call(host, "wecom_get_messages", {
                    "roomid": "room-hidden",
                }, "reader-hidden"))
                assert "text" not in hidden_messages["items"][0]["fields"]

                # 授权正文可正常搜索；只有显式空数组或合法数组才产生阅读范围
                visible = data_of(await call(host, "wecom_search", {
                    "keyword": "SYNTH-VISIBLE-BODY",
                }, "reader-all"))
                assert len(visible["items"]) == 1
                assert "SYNTH-VISIBLE-BODY" in visible["items"][0]["summary"]
                one = data_of(await call(host, "wecom_search", {}, "reader-one"))
                assert [i["roomid"] for i in one["items"]] == ["room-visible"]
                assert_denied(await call(
                    host, "wecom_get_messages", {"roomid": "room-other"}, "reader-one",
                ))
                for uid in ("invalid-string", "invalid-missing", "invalid-item"):
                    assert_denied(await call(host, "wecom_search", {}, uid))
                    assert_denied(await call(
                        host, "wecom_get_messages", {"roomid": "room-visible"}, uid,
                    ))

                # 跨企业同时间同 msgid：搜索与会话读取均逐页无重漏
                def keys(items):
                    return [(i["dataset_id"], i["corpid"], i["msgid"]) for i in items]

                full = data_of(await call(host, "wecom_search", {
                    "page_size": 50,
                }, "reader-pages"))
                page1 = data_of(await call(host, "wecom_search", {
                    "page_size": 1,
                }, "reader-pages"))
                assert page1["next_cursor"]
                page2 = data_of(await call(host, "wecom_search", {
                    "page_size": 1, "cursor": page1["next_cursor"],
                }, "reader-pages"))
                assert keys(page1["items"] + page2["items"]) == keys(full["items"])
                assert page2["next_cursor"] is None

                full_messages = data_of(await call(host, "wecom_get_messages", {
                    "roomid": "room-shared", "page_size": 50,
                }, "reader-pages"))
                messages1 = data_of(await call(host, "wecom_get_messages", {
                    "roomid": "room-shared", "page_size": 1,
                }, "reader-pages"))
                assert messages1["next_cursor"]
                messages2 = data_of(await call(host, "wecom_get_messages", {
                    "roomid": "room-shared", "page_size": 1,
                    "cursor": messages1["next_cursor"],
                }, "reader-pages"))
                assert keys(messages1["items"] + messages2["items"]) == keys(
                    full_messages["items"]
                )
                assert messages2["next_cursor"] is None

            evidence["testing7"] = {
                "result": "pass",
                "hidden_text_cannot_match_or_leak_summary": True,
                "authorized_text_search_ok": True,
                "invalid_rooms_denied_for_search_and_messages": True,
                "explicit_empty_and_valid_rooms_ok": True,
                "cross_corp_search_pagination_complete": True,
                "cross_corp_messages_pagination_complete": True,
            }
    finally:
        mock.stop()


async def main():
    t0 = time.monotonic()
    build_mod = _load_build()
    zip_path = build_mod.build()
    with zipfile.ZipFile(zip_path) as zf:
        names = zf.namelist()
        assert "wecom/plugin.json" in names and "wecom/main.py" in names
        assert not any("tests" in n or "__pycache__" in n for n in names), names

    import importlib.metadata as md

    try:
        host_version = md.version("qwenpaw")
    except Exception:
        host_version = "unknown"
    evidence = {
        "host": "QwenPaw PluginTestHost (production loader + lifecycle)",
        "host_version": host_version,
        "sdk_version": "1.0.0",
        "sqlite_version": sqlite3.sqlite_version,
        "python": sys.version.split()[0],
        "plugin_version": PLUGIN_VERSION,
        "release_zip": str(zip_path),
        "data_source": "mock HTTP source (synthetic data, controlled pages/errors)",
        "database": "SQLite (WAL), verified via independent sqlite3 mode=ro connection",
        "tier1_real_qwenpaw_host_with_mock_source": "PASS (all scenarios below)",
        "tier2_real_wecom_enterprise": "由 tests/live_wecom.py 独立运行并写出 dist/live-wecom-evidence.json（第一级通过不代替真实接入通过）",
    }

    scenarios = [
        ("Testing 1 增量去重/跨企业同名/零变更/重放", scenario_sync_dedup_cross_corp),
        ("Testing 2 批次故障回滚/重启续拉/增量补充", scenario_fault_restart_resume),
        ("Testing 3 权限/并发忙碌/来源撤权/游标失效/启停", scenario_authz_lifecycle),
        ("Testing 5 组合搜索/上下文/断源只读", scenario_search_and_context),
        ("Testing 6 角色隔离/游标安全/撤权/停用", scenario_role_isolation),
        ("Testing 7 隐藏正文/严格授权/跨企业同名分页", scenario_review_security_regressions),
    ]
    for label, fn in scenarios:
        ev = {}
        print(f"[RUN] {label}", flush=True)
        await fn(zip_path, ev)
        evidence.update(ev)
        print(f"[PASS] {label} ({time.monotonic() - t0:.1f}s)", flush=True)

    evidence["elapsed_seconds"] = round(time.monotonic() - t0, 2)
    out_path = PLUGIN_DIR / "dist" / "e2e-evidence.json"
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text(json.dumps(evidence, ensure_ascii=False, indent=2), encoding="utf-8")
    print("\n=== E2E EVIDENCE ===")
    print(json.dumps(evidence, ensure_ascii=False, indent=2))
    print(f"\nALL 6 SCENARIO GROUPS PASSED in {evidence['elapsed_seconds']}s")


if __name__ == "__main__":
    asyncio.run(main())
