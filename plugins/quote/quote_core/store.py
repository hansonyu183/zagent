"""报价草稿持久化与状态机（#215）。

状态机：pending → approved → sent；pending → rejected →（修改后）pending。
needs_pricing（待人工定价）不得确认发出。
草稿与询价消息按 (roomid, source_msgid) 全局唯一去重；按创建者隔离，越权不可见。
"""
from __future__ import annotations

import json
import sqlite3
import threading
import time
import uuid
from typing import Optional

SCHEMA = """
CREATE TABLE IF NOT EXISTS drafts (
    id TEXT PRIMARY KEY,
    owner TEXT NOT NULL,
    roomid TEXT NOT NULL,
    customer_id TEXT NOT NULL,
    source_msgid TEXT NOT NULL,
    items TEXT NOT NULL,
    price_basis TEXT NOT NULL,
    text TEXT NOT NULL,
    valid_until TEXT NOT NULL,
    status TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(roomid, source_msgid)
);
CREATE INDEX IF NOT EXISTS idx_drafts_owner ON drafts(owner, status);
"""

# 允许修改的状态：待审 / 待定价 / 已驳回（修改后回到待审）
EDITABLE = {"pending", "needs_pricing", "rejected"}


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
        except Exception:
            self._conn.close()
            self._closed = True
            raise

    def close(self) -> None:
        with self._lock:
            if not self._closed:
                self._closed = True
                self._conn.close()

    def create(self, owner: str, roomid: str, customer_id: str, source_msgid: str,
               items: list[dict], price_basis: str, text: str, valid_until: str) -> dict:
        needs_pricing = any(i.get("unit_price") is None for i in items)
        status = "needs_pricing" if needs_pricing else "pending"
        draft_id = uuid.uuid4().hex
        now = int(time.time() * 1000)
        with self._lock:
            cur = self._conn.execute(
                """INSERT OR IGNORE INTO drafts
                   (id, owner, roomid, customer_id, source_msgid, items, price_basis,
                    text, valid_until, status, created_at, updated_at)
                   VALUES(?,?,?,?,?,?,?,?,?,?,?,?)""",
                (draft_id, owner, roomid, customer_id, source_msgid,
                 json.dumps(items, ensure_ascii=False), price_basis, text,
                 valid_until, status, now, now),
            )
            self._conn.commit()
            if cur.rowcount == 0:
                # 同一询价消息已有草稿：不泄露既有草稿内容
                return {"status": "duplicate"}
            return {"status": status, "draft_id": draft_id}

    def list(self, owner: str, status: Optional[str] = None) -> list[dict]:
        sql = ("SELECT id, roomid, customer_id, source_msgid, status, valid_until,"
               " created_at, updated_at FROM drafts WHERE owner=?")
        params: list = [owner]
        if status is not None:
            sql += " AND status=?"
            params.append(status)
        sql += " ORDER BY updated_at DESC LIMIT 100"
        with self._lock:
            rows = self._conn.execute(sql, tuple(params)).fetchall()
            return [dict(r) for r in rows]

    def _owned(self, owner: str, draft_id: str) -> Optional[sqlite3.Row]:
        row = self._conn.execute(
            "SELECT * FROM drafts WHERE id=?", (draft_id,)
        ).fetchone()
        if row is None or row["owner"] != owner:
            return None  # 不存在与他人草稿同一表现，不泄露归属
        return row

    def get(self, owner: str, draft_id: str) -> Optional[dict]:
        with self._lock:
            row = self._owned(owner, draft_id)
            return _draft_dict(row) if row else None

    def update(self, owner: str, draft_id: str, text: str, items: list[dict],
               price_basis: str, valid_until: str) -> Optional[dict]:
        with self._lock:
            row = self._owned(owner, draft_id)
            if row is None or row["status"] not in EDITABLE:
                return None
            needs_pricing = any(i.get("unit_price") is None for i in items)
            status = "needs_pricing" if needs_pricing else "pending"
            self._conn.execute(
                """UPDATE drafts SET text=?, items=?, price_basis=?, valid_until=?,
                   status=?, updated_at=? WHERE id=?""",
                (text, json.dumps(items, ensure_ascii=False), price_basis,
                 valid_until, status, int(time.time() * 1000), draft_id),
            )
            self._conn.commit()
            return {"status": status, "draft_id": draft_id}

    def reject(self, owner: str, draft_id: str) -> Optional[dict]:
        return self._transition(owner, draft_id, {"pending", "needs_pricing"}, "rejected")

    def confirm(self, owner: str, draft_id: str) -> Optional[dict]:
        """审价通过；待人工定价的草稿禁止确认（不允许带自猜价格进入发出环节）。"""
        with self._lock:
            row = self._owned(owner, draft_id)
            if row is None:
                return None
            if row["status"] == "needs_pricing":
                return {"error": "pricing_required"}
            if row["status"] != "pending":
                return None
            self._conn.execute(
                "UPDATE drafts SET status='approved', updated_at=? WHERE id=?",
                (int(time.time() * 1000), draft_id),
            )
            self._conn.commit()
            return {
                "status": "approved", "draft_id": draft_id,
                "roomid": row["roomid"], "source_msgid": row["source_msgid"],
                "text": row["text"],
            }

    def mark_sent(self, owner: str, draft_id: str) -> Optional[dict]:
        return self._transition(owner, draft_id, {"approved"}, "sent")

    def _transition(self, owner: str, draft_id: str,
                    allowed: set[str], target: str) -> Optional[dict]:
        with self._lock:
            row = self._owned(owner, draft_id)
            if row is None or row["status"] not in allowed:
                return None
            self._conn.execute(
                "UPDATE drafts SET status=?, updated_at=? WHERE id=?",
                (target, int(time.time() * 1000), draft_id),
            )
            self._conn.commit()
            return {"status": target, "draft_id": draft_id}


def _draft_dict(row: sqlite3.Row) -> dict:
    return {
        "draft_id": row["id"],
        "roomid": row["roomid"],
        "customer_id": row["customer_id"],
        "source_msgid": row["source_msgid"],
        "items": json.loads(row["items"]),
        "price_basis": row["price_basis"],
        "text": row["text"],
        "valid_until": row["valid_until"],
        "status": row["status"],
        "created_at": row["created_at"],
        "updated_at": row["updated_at"],
    }
