"""开单草稿持久化与状态机（#218）。

状态机：
  pending / needs_pricing → approved（文员确认）→ done（已开单，记单号）
  pending / needs_pricing → rejected →（修改后）pending / needs_pricing
  approved → unknown（OIT 写入结果不明，禁止自动重放，人工核实）
  unknown → done（人工核实后补录单号）
needs_pricing（待人工定价）禁止确认。
草稿与报单消息按 (roomid, source_msgid) 全局唯一去重；按创建者隔离，越权不可见。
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
    source_msgid TEXT NOT NULL,
    customer_id TEXT NOT NULL,
    items TEXT NOT NULL,
    price_basis TEXT NOT NULL,
    note TEXT NOT NULL,
    status TEXT NOT NULL,
    order_no TEXT,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(roomid, source_msgid)
);
CREATE INDEX IF NOT EXISTS idx_order_drafts_owner ON drafts(owner, status);
"""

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

    def create(self, owner: str, roomid: str, source_msgid: str, customer_id: str,
               items: list[dict], price_basis: str, note: str) -> dict:
        needs_pricing = any(i.get("unit_price") is None for i in items)
        status = "needs_pricing" if needs_pricing else "pending"
        draft_id = uuid.uuid4().hex
        now = int(time.time() * 1000)
        with self._lock:
            cur = self._conn.execute(
                """INSERT OR IGNORE INTO drafts
                   (id, owner, roomid, source_msgid, customer_id, items, price_basis,
                    note, status, created_at, updated_at)
                   VALUES(?,?,?,?,?,?,?,?,?,?,?)""",
                (draft_id, owner, roomid, source_msgid, customer_id,
                 json.dumps(items, ensure_ascii=False), price_basis, note, status, now, now),
            )
            self._conn.commit()
            if cur.rowcount == 0:
                return {"status": "duplicate"}  # 不泄露既有草稿内容
            return {"status": status, "draft_id": draft_id}

    def list(self, owner: str, status: Optional[str] = None) -> list[dict]:
        sql = ("SELECT id, roomid, source_msgid, customer_id, status, order_no,"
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
        row = self._conn.execute("SELECT * FROM drafts WHERE id=?", (draft_id,)).fetchone()
        if row is None or row["owner"] != owner:
            return None  # 不存在与他人草稿同一表现
        return row

    def get(self, owner: str, draft_id: str) -> Optional[dict]:
        with self._lock:
            row = self._owned(owner, draft_id)
            return _draft_dict(row) if row else None

    def update(self, owner: str, draft_id: str, customer_id: str, items: list[dict],
               price_basis: str, note: str) -> Optional[dict]:
        with self._lock:
            row = self._owned(owner, draft_id)
            if row is None or row["status"] not in EDITABLE:
                return None
            needs_pricing = any(i.get("unit_price") is None for i in items)
            status = "needs_pricing" if needs_pricing else "pending"
            self._conn.execute(
                """UPDATE drafts SET customer_id=?, items=?, price_basis=?, note=?,
                   status=?, updated_at=? WHERE id=?""",
                (customer_id, json.dumps(items, ensure_ascii=False), price_basis,
                 note, status, int(time.time() * 1000), draft_id),
            )
            self._conn.commit()
            return {"status": status, "draft_id": draft_id}

    def reject(self, owner: str, draft_id: str) -> Optional[dict]:
        return self._transition(owner, draft_id, {"pending", "needs_pricing"}, "rejected")

    def confirm(self, owner: str, draft_id: str) -> Optional[dict]:
        """文员确认：返回写单载荷（客户 + 明细），由 Agent 经 oit_call 执行；待定价禁止确认。"""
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
            items = json.loads(row["items"])
            result = {
                "status": "approved", "draft_id": draft_id,
                "roomid": row["roomid"], "source_msgid": row["source_msgid"],
                "customer_id": row["customer_id"],
                "items": items,
                "note": row["note"],
            }
            if len(items) == 1 and items[0].get("buckets") is not None:
                item = items[0]
                result["oit_values"] = {
                    "customerId": row["customer_id"], "productId": item["product_id"],
                    "spec": item["spec"], "unitPriceYuan": item["unit_price"],
                    "buckets": item["buckets"],
                }
            return result

    def mark_written(self, owner: str, draft_id: str, order_no: str) -> Optional[dict]:
        """approved → done（写单成功）；unknown → done（人工核实后补录单号）。"""
        with self._lock:
            row = self._owned(owner, draft_id)
            if row is None or row["status"] not in ("approved", "unknown"):
                return None
            self._conn.execute(
                "UPDATE drafts SET status='done', order_no=?, updated_at=? WHERE id=?",
                (order_no, int(time.time() * 1000), draft_id),
            )
            self._conn.commit()
            return {"status": "done", "draft_id": draft_id, "order_no": order_no}

    def mark_unknown(self, owner: str, draft_id: str) -> Optional[dict]:
        """OIT 写入结果不明：标 unknown，禁止自动重放，等待人工核实。"""
        return self._transition(owner, draft_id, {"approved"}, "unknown")

    def mark_quote_conflict(self, owner: str, draft_id: str) -> Optional[dict]:
        """服务端报价/规格冲突：作废旧确认，必须重新询价并再次人工确认。"""
        return self._transition(owner, draft_id, {"approved"}, "needs_pricing")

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
        "source_msgid": row["source_msgid"],
        "customer_id": row["customer_id"],
        "items": json.loads(row["items"]),
        "price_basis": row["price_basis"],
        "note": row["note"],
        "status": row["status"],
        "order_no": row["order_no"],
        "created_at": row["created_at"],
        "updated_at": row["updated_at"],
    }
