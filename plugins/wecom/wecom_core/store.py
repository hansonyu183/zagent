"""持久化：SQLite（WAL），批次与游标同事务提交。

只读查询绝不执行写操作；写入只发生在同步批次与运行状态记录中。
唯一键 (dataset_id, corpid, msgid) 保证跨企业同名标识不互相覆盖，重复内容不重复计数。
"""
from __future__ import annotations

import hashlib
import json
import secrets
import sqlite3
import threading
import time
from typing import Any, Optional

from .config import Dataset

SCHEMA = """
CREATE TABLE IF NOT EXISTS records (
    dataset_id TEXT NOT NULL,
    corpid TEXT NOT NULL,
    msgid TEXT NOT NULL,
    seq INTEGER,
    roomid TEXT NOT NULL,
    msgtime INTEGER NOT NULL,
    msgtype TEXT NOT NULL,
    source_version TEXT NOT NULL,
    payload TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (dataset_id, corpid, msgid)
);
CREATE INDEX IF NOT EXISTS idx_records_time ON records(corpid, roomid, msgtime, msgid);

CREATE TABLE IF NOT EXISTS cursors (
    dataset_id TEXT NOT NULL,
    scope_key TEXT NOT NULL,
    position TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (dataset_id, scope_key)
);

CREATE TABLE IF NOT EXISTS runs (
    run_id TEXT PRIMARY KEY,
    dataset_id TEXT NOT NULL,
    scope_key TEXT NOT NULL,
    status TEXT NOT NULL,
    inserted INTEGER NOT NULL DEFAULT 0,
    updated INTEGER NOT NULL DEFAULT 0,
    duplicate INTEGER NOT NULL DEFAULT 0,
    failed_stage TEXT,
    error_code TEXT,
    hint TEXT,
    trigger TEXT NOT NULL DEFAULT 'manual',
    started_at INTEGER NOT NULL,
    finished_at INTEGER
);
CREATE INDEX IF NOT EXISTS idx_runs_dataset_time ON runs(dataset_id, started_at);

CREATE TABLE IF NOT EXISTS outbox (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    source_key TEXT NOT NULL,
    kind TEXT NOT NULL,
    roomid TEXT NOT NULL,
    body TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    attempts INTEGER NOT NULL DEFAULT 0,
    next_retry_at INTEGER NOT NULL DEFAULT 0,
    last_error TEXT,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(source_key, kind)
);
CREATE INDEX IF NOT EXISTS idx_outbox_status ON outbox(status, next_retry_at);

CREATE TABLE IF NOT EXISTS meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
"""


class Store:
    def __init__(self, db_path: str):
        self._lock = threading.RLock()
        self._closed = False
        self._conn = sqlite3.connect(db_path, timeout=10, check_same_thread=False)
        try:
            self._conn.row_factory = sqlite3.Row
            self._conn.execute("PRAGMA journal_mode=WAL")
            self._conn.execute("PRAGMA busy_timeout=5000")
            self._conn.executescript(SCHEMA)
            run_cols = {r["name"] for r in self._conn.execute("PRAGMA table_info(runs)")}
            if "trigger" not in run_cols:
                # 既有库迁移：补 run 来源标记，历史记录视为 manual
                self._conn.execute(
                    "ALTER TABLE runs ADD COLUMN trigger TEXT NOT NULL DEFAULT 'manual'"
                )
                self._conn.commit()
            row = self._conn.execute("SELECT value FROM meta WHERE key='cursor_secret'").fetchone()
            if row is None:
                self._conn.execute(
                    "INSERT OR IGNORE INTO meta(key, value) VALUES('cursor_secret', ?)",
                    (secrets.token_hex(32),),
                )
                self._conn.commit()
        except Exception:
            self._conn.close()
            self._closed = True
            raise

    def close(self) -> None:
        with self._lock:
            if not self._closed:
                self._closed = True
                self._conn.close()

    def cursor_secret(self) -> bytes:
        with self._lock:
            row = self._conn.execute("SELECT value FROM meta WHERE key='cursor_secret'").fetchone()
            return row["value"].encode("utf-8")

    # ---- 同步写入 ----

    def mark_interrupted_runs(self, dataset_id: str, scope_key: str) -> None:
        """插件重启后清理上次遗留的 running 标记，不改变已提交批次与游标。"""
        now = int(time.time() * 1000)
        with self._lock:
            self._conn.execute(
                """UPDATE runs SET status='interrupted', finished_at=?,
                   hint='上次运行在结束前中断；重试 wecom_sync 将从已提交位置继续'
                   WHERE dataset_id=? AND scope_key=? AND status='running'""",
                (now, dataset_id, scope_key),
            )
            self._conn.commit()

    def start_run(self, run_id: str, dataset_id: str, scope_key: str,
                  trigger: str = "manual") -> None:
        now = int(time.time() * 1000)
        with self._lock:
            self._conn.execute(
                """INSERT INTO runs(run_id, dataset_id, scope_key, status, trigger, started_at)
                   VALUES(?,?,?,?,?,?)""",
                (run_id, dataset_id, scope_key, "running", trigger, now),
            )
            self._conn.commit()

    def get_cursor(self, dataset_id: str, scope_key: str) -> Optional[str]:
        with self._lock:
            row = self._conn.execute(
                "SELECT position FROM cursors WHERE dataset_id=? AND scope_key=?",
                (dataset_id, scope_key),
            ).fetchone()
            return row["position"] if row else None

    def commit_batch(
        self,
        ds: Dataset,
        scope_key: str,
        run_id: str,
        items: list[dict],
        next_position: str,
        counts: dict,
    ) -> dict:
        """单事务提交一批记录 + 进度游标 + 运行计数；失败整体回滚并抛异常。"""
        delta = {"inserted": 0, "updated": 0, "duplicate": 0}
        allowed = set(ds.persist_fields) | {"text", "roomid", "msgtime", "msgtype"}
        with self._lock:
            try:
                self._conn.execute("BEGIN IMMEDIATE")
                for rec in items:
                    if not isinstance(rec, dict):
                        raise ValueError("record_not_object")
                    msgid = rec.get("msgid")
                    # 让 NOT NULL 约束在数据库层拒绝非法记录（整批回滚）
                    msgtime = int(rec.get("msgtime", 0))
                    roomid = str(rec.get("roomid", ""))
                    msgtype = str(rec.get("msgtype", ""))
                    seq = rec.get("seq")
                    seq_int = int(seq) if seq is not None and str(seq).lstrip("-").isdigit() else None
                    version = rec.get("version")
                    if version is None:
                        version = _stable_hash({
                            k: v for k, v in rec.items() if k in allowed
                        })
                    version_str = str(version)
                    text_field = rec.get("text")
                    content_text = (
                        text_field.get("content", "") if isinstance(text_field, dict)
                        else (str(text_field) if text_field is not None else "")
                    )
                    payload_dict = {
                        k: v for k, v in rec.items()
                        if k in ds.persist_fields and k in allowed
                    }
                    # 只保留白名单字段；文本字段从 text.content 提取
                    payload = {k: payload_dict[k] for k in ds.persist_fields if k in payload_dict}
                    if "text" in ds.persist_fields:
                        payload["text"] = content_text
                    body = json.dumps(payload, ensure_ascii=False, sort_keys=True)

                    row = self._conn.execute(
                        """SELECT source_version FROM records
                           WHERE dataset_id=? AND corpid=? AND msgid=?""",
                        (ds.id, ds.corpid, msgid),
                    ).fetchone()
                    now = int(time.time() * 1000)
                    if row is None:
                        self._conn.execute(
                            """INSERT INTO records
                               (dataset_id, corpid, msgid, seq, roomid, msgtime, msgtype,
                                source_version, payload, updated_at)
                               VALUES(?,?,?,?,?,?,?,?,?,?)""",
                            (ds.id, ds.corpid, msgid, seq_int, roomid, msgtime, msgtype,
                             version_str, body, now),
                        )
                        delta["inserted"] += 1
                    elif row["source_version"] != version_str:
                        self._conn.execute(
                            """UPDATE records SET seq=?, roomid=?, msgtime=?, msgtype=?,
                               source_version=?, payload=?, updated_at=?
                               WHERE dataset_id=? AND corpid=? AND msgid=?""",
                            (seq_int, roomid, msgtime, msgtype, version_str, body, now,
                             ds.id, ds.corpid, msgid),
                        )
                        delta["updated"] += 1
                    else:
                        delta["duplicate"] += 1

                self._conn.execute(
                    """INSERT INTO cursors(dataset_id, scope_key, position, updated_at)
                       VALUES(?,?,?,?)
                       ON CONFLICT(dataset_id, scope_key)
                       DO UPDATE SET position=excluded.position, updated_at=excluded.updated_at""",
                    (ds.id, scope_key, next_position, int(time.time() * 1000)),
                )
                total_ins = counts["inserted"] + delta["inserted"]
                total_upd = counts["updated"] + delta["updated"]
                total_dup = counts["duplicate"] + delta["duplicate"]
                self._conn.execute(
                    "UPDATE runs SET inserted=?, updated=?, duplicate=? WHERE run_id=?",
                    (total_ins, total_upd, total_dup, run_id),
                )
                self._conn.commit()
            except Exception:
                self._conn.rollback()
                raise
        for k in delta:
            counts[k] += delta[k]
        return delta

    def finish_run(self, run_id: str, status: str,
                   failed_stage: Optional[str], error_code: Optional[str],
                   hint: Optional[str]) -> None:
        now = int(time.time() * 1000)
        with self._lock:
            self._conn.execute(
                """UPDATE runs SET status=?, failed_stage=?, error_code=?, hint=?, finished_at=?
                   WHERE run_id=?""",
                (status, failed_stage, error_code, hint, now, run_id),
            )
            self._conn.commit()

    # ---- 管理状态只读 ----

    def get_run(self, run_id: str, allowed_dataset_ids: list[str]) -> Optional[dict]:
        if not allowed_dataset_ids:
            return None
        marks = ",".join("?" for _ in allowed_dataset_ids)
        with self._lock:
            row = self._conn.execute(
                f"SELECT * FROM runs WHERE run_id=? AND dataset_id IN ({marks})",
                (run_id, *allowed_dataset_ids),
            ).fetchone()
            return _run_dict(row) if row else None

    def latest_run(self, allowed_dataset_ids: list[str]) -> Optional[dict]:
        if not allowed_dataset_ids:
            return None
        marks = ",".join("?" for _ in allowed_dataset_ids)
        with self._lock:
            row = self._conn.execute(
                f"SELECT * FROM runs WHERE dataset_id IN ({marks}) "
                "ORDER BY started_at DESC, rowid DESC LIMIT 1",
                tuple(allowed_dataset_ids),
            ).fetchone()
            return _run_dict(row) if row else None

    # ---- 出站 outbox（#211）：业务键唯一去重，结果不明不自动重发 ----

    def enqueue_outbox(self, source_key: str, kind: str, roomid: str, body: str) -> bool:
        """返回是否新入队；同 (source_key, kind) 重放返回 False，不重复发送。"""
        now = int(time.time() * 1000)
        with self._lock:
            cur = self._conn.execute(
                """INSERT OR IGNORE INTO outbox
                   (source_key, kind, roomid, body, status, created_at, updated_at)
                   VALUES(?,?,?,?,'pending',?,?)""",
                (source_key, kind, roomid, body, now, now),
            )
            self._conn.commit()
            return cur.rowcount > 0

    def get_outbox(self, source_key: str, kind: str, roomid: str) -> Optional[dict]:
        with self._lock:
            row = self._conn.execute(
                "SELECT * FROM outbox WHERE source_key=? AND kind=? AND roomid=?",
                (source_key, kind, roomid),
            ).fetchone()
            return dict(row) if row else None

    def recover_outbox(self) -> None:
        """进程重启时，上次发送中的结果无法确证，只能转人工核实。"""
        now = int(time.time() * 1000)
        with self._lock:
            self._conn.execute(
                """UPDATE outbox SET status='unknown', last_error='send_interrupted',
                   updated_at=? WHERE status='sending'""",
                (now,),
            )
            self._conn.commit()

    def due_outbox(self, now: int) -> list[dict]:
        with self._lock:
            rows = self._conn.execute(
                """SELECT * FROM outbox
                   WHERE status='pending' AND next_retry_at<=? ORDER BY id""",
                (now,),
            ).fetchall()
            return [dict(r) for r in rows]

    def mark_outbox(self, ids: list[int], status: str, error: Optional[str] = None,
                    next_retry_at: int = 0, attempts: Optional[int] = None) -> None:
        now = int(time.time() * 1000)
        with self._lock:
            for oid in ids:
                if attempts is None:
                    self._conn.execute(
                        "UPDATE outbox SET status=?, last_error=?, updated_at=? WHERE id=?",
                        (status, error, now, oid),
                    )
                else:
                    self._conn.execute(
                        """UPDATE outbox SET status=?, last_error=?, next_retry_at=?,
                           attempts=?, updated_at=? WHERE id=?""",
                        (status, error, next_retry_at, attempts, now, oid),
                    )
            self._conn.commit()

    def outbox_summary(self) -> dict:
        with self._lock:
            rows = self._conn.execute(
                "SELECT status, COUNT(*) AS n FROM outbox GROUP BY status"
            ).fetchall()
            return {r["status"]: r["n"] for r in rows}

    # ---- 只读查询（绝不写库） ----

    def query_records(self, sql: str, params: tuple) -> list[dict]:
        with self._lock:
            rows = self._conn.execute(sql, params).fetchall()
            return [dict(r) for r in rows]


def _stable_hash(obj) -> str:
    raw = json.dumps(obj, ensure_ascii=False, sort_keys=True)
    return hashlib.sha256(raw.encode("utf-8")).hexdigest()


def _run_dict(row: sqlite3.Row) -> dict:
    return {
        "run_id": row["run_id"],
        "dataset_id": row["dataset_id"],
        "status": row["status"],
        "inserted": row["inserted"],
        "updated": row["updated"],
        "duplicate": row["duplicate"],
        "failed_stage": row["failed_stage"],
        "error_code": row["error_code"],
        "hint": row["hint"],
        "trigger": row["trigger"],
        "started_at": row["started_at"],
        "finished_at": row["finished_at"],
    }
