"""Testing 4：真实企业微信端到端验证（官方 Windows SDK v4 直连 + 真实 PluginTestHost 发布包）。

与第一级测试相同的公开入口：构建发布 zip -> 解包 -> PluginTestHost.install 安装 -> 通过
host.call_tool 调用四个工具 -> 用独立 sqlite3 连接（mode=ro + PRAGMA query_only=ON）回读核对。
唯一区别：数据源为 dataset.source.type="sdk" 直连官方会话存档 SDK，真实拉取、RSA 解密、落库。

凭证安全约束：
- 仅从本地 .env（默认仓库工作区根目录 .env，可用 --env 指定）与命令行参数读取凭证。
- corpid / Secret / 私钥内容绝不写入证据 JSON、工单或 PR；异常时证据只记录异常类型名/安全错误码。
- 证据仅写脱敏计数、布尔核对结论、publickey_ver 与 roomid 的哈希短指纹，不写消息正文与员工 ID。

前置条件（缺一时脚本以非零退出并写明阻塞码）：
1. 企业微信后台会话内容存档（服务版试用）确认函审核通过并已点「立即开启」。
2. 后台已设置：开启范围（仅测试成员）、可信 IP（本机公网出口 IP）、消息加密公钥（对应本地私钥）。
3. .env 已填 WECOM_CORPID、WECOM_ARCHIVE_SECRET、WECOM_PRIVATE_KEY（私钥路径已预填）。
4. 开启生效后，测试成员客户端登录确认存档告知页，在专用测试群发送含 --marker 的合成消息。

运行示例（使用 QwenPaw Desktop 自带 Python 3.11）：
  PY="/d/Program Files/QwenPaw Desktop/binaries/python-runtime/python/python.exe"
  PYTHONUTF8=1 "$PY" -B plugins/wecom/tests/live_wecom.py --marker SYNTH-REAL- --incremental-marker SYNTH-REAL-002

增量核对流程：脚本先完成首次同步、重跑、搜索与上下文核对，然后提示发送增量消息；在 --wait-seconds
内每 --poll-interval 秒通过 wecom_sync 轮询，直到数据库（独立只读连接）出现包含 --incremental-marker
且不在基线 msgid 集合中的新记录，再核对其可搜索、可读、再次重跑零新增。
"""
from __future__ import annotations

import argparse
import asyncio
import hashlib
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

sys.path.insert(0, str(PLUGIN_DIR))
from wecom_core.sdk_source import SdkWeComSource  # noqa: E402

DENIED_TEXT = '{"error": "access_denied"}'
DS_ID = "ds-live-wecom"
SYNC_USER = "live-sync-admin-synth"
READ_USER = "live-reader-synth"
OUTSIDER_USER = "live-outsider-synth"
PLUGIN_VERSION = "0.3.0"


def load_env_file(path: Path) -> dict[str, str]:
    out: dict[str, str] = {}
    for raw_line in path.read_text(encoding="utf-8").splitlines():
        line = raw_line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        k, v = line.split("=", 1)
        k, v = k.strip(), v.strip()
        if len(v) >= 2 and v[0] == v[-1] and v[0] in ("'", '"'):
            v = v[1:-1]
        if k:
            out[k] = v
    return out


def find_env_file(arg: str | None) -> Path:
    if arg:
        return Path(arg)
    candidates = []
    for base in (PLUGIN_DIR.parents[1], PLUGIN_DIR.parents[2], Path.cwd()):
        candidates.append(base / ".env")
    for c in candidates:
        if c.is_file():
            return c
    raise FileNotFoundError("no .env found (use --env)")


def find_sdk_lib(arg: str | None) -> Path:
    if arg:
        return Path(arg)
    if os.environ.get("WECOM_SDK_LIBRARY"):
        return Path(os.environ["WECOM_SDK_LIBRARY"])
    rel = Path("sdk-local/v4/C_sdk/FinanceSdkDemo/WeWorkFinanceSdk.dll")
    for base in (PLUGIN_DIR.parents[1], PLUGIN_DIR.parents[2]):
        if (base / rel).is_file():
            return base / rel
    raise FileNotFoundError("official WeWorkFinanceSdk.dll not found (use --sdk-lib)")


def text_of(res) -> str:
    return "".join(getattr(b, "text", None) or "" for b in res.content)


def data_of(res) -> dict:
    return json.loads(text_of(res))


def ro_query(db_path: Path, sql: str, params=()) -> list[dict]:
    conn = sqlite3.connect(f"file:{db_path.as_posix()}?mode=ro", uri=True, timeout=10)
    try:
        conn.row_factory = sqlite3.Row
        conn.execute("PRAGMA query_only = ON")
        return [dict(r) for r in conn.execute(sql, params).fetchall()]
    finally:
        conn.close()


def db_records(conn_path: Path, roomid: str) -> list[dict]:
    return ro_query(
        conn_path,
        "SELECT msgid, seq, roomid, msgtime, msgtype, payload FROM records "
        "WHERE dataset_id=? AND roomid=? ORDER BY msgtime ASC, msgid ASC",
        (DS_ID, roomid),
    )


def text_of_rec(rec: dict) -> str:
    try:
        p = json.loads(rec["payload"])
    except Exception:
        return ""
    t = p.get("text", "")
    return t if isinstance(t, str) else ""


def content_text(msg: dict) -> str:
    t = msg.get("text")
    if isinstance(t, dict):
        return str(t.get("content", ""))
    return t if isinstance(t, str) else ""


def short_hash(value: str) -> str:
    return hashlib.sha256(value.encode("utf-8")).hexdigest()[:12]


def discover_roomid(corpid: str, secret: str, dll: Path, key_path: str,
                    key_map: dict[str, str], marker: str) -> tuple[str | None, int | None]:
    """仅内存拉取定位含 marker 的合成消息所在测试群 roomid，不落盘、不写日志正文。"""
    src = SdkWeComSource(
        corpid=corpid, secret=secret, library_path=str(dll),
        private_key_path=key_path, private_keys=key_map, timeout=15.0,
    )
    try:
        cursor = "0"
        best: tuple[int, int, str, int] | None = None  # (msgtime, seq, roomid, ver)
        for _ in range(20):
            page = src.fetch_page(cursor, [], 1000)
            for m in page["items"]:
                rid = str(m.get("roomid", ""))
                if rid and marker in content_text(m):
                    key = (int(m.get("msgtime", 0)), int(m.get("seq", 0)))
                    if best is None or key > (best[0], best[1]):
                        best = (key[0], key[1], rid, int(m.get("publickey_ver") or 0))
            if not page["has_more"] or page["next_cursor"] == cursor:
                break
            cursor = page["next_cursor"]
        if best is None:
            return None, None
        return best[2], best[3]
    finally:
        src.close()


def build_zip() -> Path:
    spec = importlib.util.spec_from_file_location("wecom_build", PLUGIN_DIR / "build.py")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod.build()


async def call(host, name: str, args: dict, user_id: str):
    return await host.call_tool(name, args, user_id=user_id)


async def run_live(args) -> dict:
    t0 = time.monotonic()
    ev: dict = {
        "test": "Testing 4 真实企微端到端验证（官方 Windows SDK v4 直连 + PluginTestHost 发布包 + mode=ro 独立回读）",
        "plugin_version": PLUGIN_VERSION,
        "finance_sdk": "WeCom Windows SDK v4.0",
        "data_source_type": "sdk",
        "database": "isolated temp SQLite (WAL), independent sqlite3 mode=ro + query_only readback",
        "persist_fields": ["text"],
        "checks": {},
        "counts": {},
    }

    env_path = find_env_file(args.env)
    env = load_env_file(env_path)
    corpid = env.get("WECOM_CORPID", "").strip()
    secret = env.get("WECOM_ARCHIVE_SECRET", "").strip()
    key_path = env.get("WECOM_PRIVATE_KEY", "").strip()
    key_map: dict[str, str] = {}
    if env.get("WECOM_PRIVATE_KEYS_JSON"):
        raw_map = json.loads(env["WECOM_PRIVATE_KEYS_JSON"])
        if isinstance(raw_map, dict):
            key_map = {str(k): str(v) for k, v in raw_map.items() if str(k) and str(v)}

    if not corpid or not secret:
        ev.update({"overall": "BLOCKED", "error_code": "missing_corpid_or_secret_in_env"})
        return ev
    if not key_path or not Path(key_path).is_file():
        ev.update({"overall": "BLOCKED", "error_code": "private_key_file_missing"})
        return ev
    dll = find_sdk_lib(args.sdk_lib)
    if not dll.is_file():
        ev.update({"overall": "BLOCKED", "error_code": "sdk_dll_missing"})
        return ev

    # 预检（内存中）：未指定 --roomid 时按 marker 找到目标测试群
    roomid = args.roomid or ""
    publickey_ver = int(args.publickey_ver) if args.publickey_ver else None
    if not roomid:
        try:
            roomid_found, ver_found = discover_roomid(
                corpid, secret, dll, key_path, key_map, args.marker
            )
        except Exception as exc:
            # 预检拉取失败：只记录安全错误码/异常类型名，不写异常原文（可能含敏感上下文）
            code = getattr(exc, "code", None) or type(exc).__name__
            ev.update({"overall": "BLOCKED", "error_code": f"preflight_{code}"})
            return ev
        if not roomid_found:
            ev.update({
                "overall": "BLOCKED",
                "error_code": "synthetic_marker_not_found_check_open_and_scope",
            })
            return ev
        roomid = roomid_found
        if publickey_ver is None and ver_found:
            publickey_ver = ver_found

    ev["roomid_sha256_12"] = short_hash(roomid)
    if publickey_ver is not None:
        ev["publickey_ver"] = publickey_ver

    zip_path = build_zip()
    tmp = tempfile.mkdtemp(prefix="wecom-live-t4-")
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
                "id": DS_ID,
                "corpid": corpid,
                "scopes": [roomid],
                "start_cursor": "0",
                "page_limit": 100,
                "persist_body": True,
                "persist_fields": ["text"],
                "visible_fields": ["text"],
                "source": {
                    "type": "sdk",
                    "library_path": str(dll),
                    "private_key_path": key_path,
                    "private_keys": key_map,
                    "secret_env": "WECOM_ARCHIVE_SECRET",
                    "timeout_seconds": 15,
                },
            }],
            "sync_grants": {SYNC_USER: [DS_ID]},
            "read_grants": {
                READ_USER: [{"dataset_id": DS_ID, "corpid": corpid, "rooms": [roomid]}],
            },
        }

        async with PluginTestHost(root) as host:
            res = await host.install(plugin_dir, config=cfg)
            assert res.ok and res.version == PLUGIN_VERSION, "plugin install failed"
            db_path = root / "plugin-data" / "wecom" / "wecom.db"
            assert db_records(db_path, roomid) == [], "install must not auto-pull"
            ev["checks"]["install_did_not_pull"] = True

            # 1. 首次同步（仅同步权账号）
            r1 = await call(host, "wecom_sync", {"dataset_id": DS_ID}, SYNC_USER)
            assert r1.is_error is False, f"initial sync tool error: {data_of(r1).get('error_code')}"
            d1 = data_of(r1)
            raw1 = text_of(r1)
            assert corpid not in raw1 and secret not in raw1 and args.marker not in raw1 and roomid not in raw1, \
                "sync output leaked sensitive content"
            assert d1["status"] == "succeeded" and d1["inserted"] >= 1, \
                f"initial sync not succeeded/inserted>=1: {d1['status']}"

            rs = await call(host, "wecom_sync_status", {"run_id": d1["run_id"]}, SYNC_USER)
            ds_status = data_of(rs)["run"]
            assert ds_status["status"] == "succeeded" and ds_status["inserted"] == d1["inserted"]
            raw_rs = text_of(rs)
            assert corpid not in raw_rs and secret not in raw_rs and args.marker not in raw_rs

            rows1 = db_records(db_path, roomid)
            assert len(rows1) == d1["inserted"], (len(rows1), d1["inserted"])
            marker_msgids = [r["msgid"] for r in rows1 if args.marker in text_of_rec(r)]
            assert marker_msgids, "marker synthetic record not found in DB after initial sync"
            ev["checks"]["initial_inserted_and_db_verified"] = True
            ev["checks"]["sync_and_status_outputs_sanitized"] = True
            ev["counts"]["initial_inserted"] = d1["inserted"]
            ev["counts"]["rows_after_initial"] = len(rows1)
            baseline_msgids = {r["msgid"] for r in rows1}
            cur_before = ro_query(db_path, "SELECT position FROM cursors WHERE dataset_id=?", (DS_ID,))

            # 2. 重跑零新增（重放不重复）
            r2 = await call(host, "wecom_sync", {"dataset_id": DS_ID}, SYNC_USER)
            d2 = data_of(r2)
            assert r2.is_error is False and d2["inserted"] == 0 and d2["updated"] == 0, d2
            rows2 = db_records(db_path, roomid)
            cur_after = ro_query(db_path, "SELECT position FROM cursors WHERE dataset_id=?", (DS_ID,))
            assert len(rows2) == len(rows1) and [r["msgid"] for r in rows2] == [r["msgid"] for r in rows1]
            assert cur_before == cur_after, "re-run must not change committed cursor when no new data"
            ev["checks"]["rerun_zero_change_and_cursor_unchanged"] = True
            ev["counts"]["rerun_inserted"] = d2["inserted"]
            ev["counts"]["rerun_updated"] = d2["updated"]

            # 3. 角色隔离与统一拒绝（不产生任何写库）
            denied_results = [
                await call(host, "wecom_search", {"keyword": args.marker}, SYNC_USER),
                await call(host, "wecom_get_messages", {"roomid": roomid}, SYNC_USER),
                await call(host, "wecom_sync", {"dataset_id": DS_ID}, READ_USER),
                await call(host, "wecom_sync_status", {}, READ_USER),
                await call(host, "wecom_sync", {}, OUTSIDER_USER),
                await call(host, "wecom_sync_status", {}, OUTSIDER_USER),
                await call(host, "wecom_search", {"keyword": args.marker}, OUTSIDER_USER),
                await call(host, "wecom_get_messages", {"roomid": roomid}, OUTSIDER_USER),
            ]
            assert all(x.is_error is True and text_of(x) == DENIED_TEXT for x in denied_results), \
                "role isolation denial text mismatch"
            assert db_records(db_path, roomid) == rows2
            ev["checks"]["role_isolation_and_uniform_denial_ok"] = True

            # 4. 授权账号搜索与上下文读取，与独立只读库比对
            sr = await call(host, "wecom_search",
                            {"keyword": args.marker, "roomid": roomid, "page_size": 50}, READ_USER)
            assert sr.is_error is False
            sd = data_of(sr)
            assert sd["items"] and all(i["roomid"] == roomid for i in sd["items"]), "search miss or scope leak"
            hit_msgid = next((i["msgid"] for i in sd["items"] if i["msgid"] in marker_msgids), None)
            assert hit_msgid is not None, "search hit is not the expected synthetic marker msgid"

            sr_empty = await call(host, "wecom_search",
                                  {"keyword": args.marker + "-NOT-EXIST-9Z", "roomid": roomid}, READ_USER)
            assert data_of(sr_empty)["items"] == [], "expected empty search result"
            ev["checks"]["search_hit_and_empty_result_ok"] = True

            gm = await call(host, "wecom_get_messages", {
                "roomid": roomid, "anchor_msgid": hit_msgid,
                "context_before": 2, "context_after": 2, "page_size": 20,
            }, READ_USER)
            assert gm.is_error is False
            gm_items = data_of(gm)["items"]
            all_db_rows = db_records(db_path, roomid)
            idx = next(i for i, r in enumerate(all_db_rows) if r["msgid"] == hit_msgid)
            expected_slice = all_db_rows[max(0, idx - 2): idx + 3]
            actual_pairs = [(i["msgid"], i["fields"].get("text"), i["msgtime"]) for i in gm_items]
            expected_pairs = [(r["msgid"], text_of_rec(r), r["msgtime"]) for r in expected_slice]
            assert actual_pairs == expected_pairs, "context window mismatch with DB records"
            assert all(set(i["fields"].keys()) <= {"text"} for i in gm_items), "visible_fields exceeded"
            ev["checks"]["context_matches_db_and_visible_fields"] = True

            # 5. 增量同步核对
            if args.skip_incremental:
                ev["overall"] = "INCOMPLETE"
                ev["error_code"] = "incremental_skipped_by_flag"
            else:
                print(
                    f"\n>>> 首次入库、重跑、搜索与上下文核对已通过。现在请在测试群中发送一条包含「{args.incremental_marker}」的新消息。\n"
                    f">>> 脚本将在 {args.wait_seconds} 秒内每 {args.poll_interval} 秒自动触发 wecom_sync 轮询（Ctrl+C 中止）。\n",
                    flush=True,
                )
                deadline = time.monotonic() + args.wait_seconds
                new_hit = None
                last_d = None
                while time.monotonic() < deadline:
                    rn = await call(host, "wecom_sync", {"dataset_id": DS_ID}, SYNC_USER)
                    assert rn.is_error is False, f"incremental sync failed: {data_of(rn).get('error_code')}"
                    last_d = data_of(rn)
                    assert last_d["status"] in ("succeeded", "no_change"), f"unexpected sync status: {last_d['status']}"
                    new_rows = [
                        r for r in db_records(db_path, roomid)
                        if r["msgid"] not in baseline_msgids and args.incremental_marker in text_of_rec(r)
                    ]
                    if new_rows:
                        new_hit = new_rows[0]
                        break
                    await asyncio.sleep(args.poll_interval)

                if new_hit is None:
                    ev["overall"] = "INCOMPLETE"
                    ev["error_code"] = "incremental_marker_timeout"
                    ev["counts"]["rows_after_incremental_wait"] = len(db_records(db_path, roomid))
                    return ev

                rows_inc = db_records(db_path, roomid)
                cur_inc = ro_query(db_path, "SELECT position FROM cursors WHERE dataset_id=?", (DS_ID,))
                assert cur_inc != cur_before, "cursor did not advance on incremental sync"
                sr_inc = await call(host, "wecom_search",
                                    {"keyword": args.incremental_marker, "roomid": roomid}, READ_USER)
                assert sr_inc.is_error is False
                inc_items = data_of(sr_inc)["items"]
                assert any(i["msgid"] == new_hit["msgid"] for i in inc_items), \
                    "incremental message not searchable by authorized reader"

                r_inc2 = await call(host, "wecom_sync", {"dataset_id": DS_ID}, SYNC_USER)
                assert data_of(r_inc2)["inserted"] == 0, "post-incremental re-run must insert zero"
                assert len(db_records(db_path, roomid)) == len(rows_inc)

                ev["checks"]["incremental_sync_and_cursor_verified"] = True
                ev["checks"]["incremental_searchable_and_rerun_zero"] = True
                ev["counts"]["rows_after_incremental"] = len(rows_inc)
                ev["counts"]["post_incremental_rerun_inserted"] = 0
                ev["overall"] = "PASS"

            ev["elapsed_seconds"] = round(time.monotonic() - t0, 2)
            return ev
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


def main() -> int:
    parser = argparse.ArgumentParser(description="Testing 4 真实企业微信端到端验证")
    parser.add_argument("--env", default=None, help="本地 .env 路径")
    parser.add_argument("--sdk-lib", default=None, help="官方 v4 WeWorkFinanceSdk.dll 路径")
    parser.add_argument("--marker", default="SYNTH-REAL-", help="首次核对合成消息标记子串")
    parser.add_argument("--roomid", default=None, help="测试群 roomid（不填则按 marker 在内存预检定位）")
    parser.add_argument("--publickey-ver", default=None, help="公钥版本号 publickey_ver（可选，仅记录）")
    parser.add_argument("--incremental-marker", default="SYNTH-REAL-002", help="增量核对合成消息标记子串")
    parser.add_argument("--wait-seconds", type=int, default=300, help="等待增量消息的最长秒数")
    parser.add_argument("--poll-interval", type=float, default=5.0, help="增量轮询间隔秒数")
    parser.add_argument("--skip-incremental", action="store_true", help="仅做部分核对（不计完整 PASS）")
    args = parser.parse_args()

    ev_path = PLUGIN_DIR / "dist" / "live-wecom-evidence.json"
    ev_path.parent.mkdir(parents=True, exist_ok=True)
    try:
        ev = asyncio.run(run_live(args))
    except KeyboardInterrupt:
        ev = {"overall": "INTERRUPTED", "error_code": "user_cancelled"}
    except AssertionError as exc:
        # AssertionError 消息由本脚本构造，只含安全状态码与计数；为稳妥仅取布尔提示类别
        msg = str(exc)
        safe_msg = msg if msg and len(msg) < 120 and "corpid" not in msg.lower() and "=" not in msg else "assertion_failed"
        ev = {"overall": "FAILED", "error_code": safe_msg}
    except Exception as exc:
        ev = {"overall": "FAILED", "error_code": getattr(exc, "code", None) or type(exc).__name__}

    ev_path.write_text(json.dumps(ev, ensure_ascii=False, indent=2), encoding="utf-8")
    print("\n=== LIVE WECOM EVIDENCE (sanitized) ===")
    print(json.dumps(ev, ensure_ascii=False, indent=2))
    return 0 if ev.get("overall") == "PASS" else (3 if ev.get("overall") == "BLOCKED" else 2)


if __name__ == "__main__":
    raise SystemExit(main())
