"""开单草稿持久化与状态机（#218）。

状态机：
  pending / needs_pricing → approved（本人确认当前版本）→ done（OIT 回读确证）
  pending / needs_pricing → rejected →（修改后）pending / needs_pricing
  approved → unknown（OIT 写入结果不明，禁止自动重放，人工核实）
  unknown → done（人工核实后补录单号）
needs_pricing（待人工定价）禁止确认。
草稿与报单消息按 (roomid, source_msgid) 全局唯一去重；按创建者隔离，越权不可见。
"""
from __future__ import annotations

import hashlib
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
    revision INTEGER NOT NULL DEFAULT 1,
    content_hash TEXT NOT NULL,
    confirmed_by TEXT,
    confirmed_revision INTEGER,
    confirmed_content_hash TEXT,
    written_by TEXT,
    written_revision INTEGER,
    written_content_hash TEXT,
    verification TEXT,
    oit_record_id TEXT,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(roomid, source_msgid)
);
CREATE INDEX IF NOT EXISTS idx_order_drafts_owner ON drafts(owner, status);
"""

EDITABLE = {"pending", "needs_pricing", "rejected"}


def _content_hash(roomid: str, source_msgid: str, customer_id: str,
                  items: list[dict], price_basis: str, note: str) -> str:
    payload = {
        "roomid": roomid, "source_msgid": source_msgid, "customer_id": customer_id,
        "items": items, "price_basis": price_basis, "note": note,
    }
    encoded = json.dumps(payload, ensure_ascii=False, sort_keys=True,
                         separators=(",", ":")).encode("utf-8")
    return hashlib.sha256(encoded).hexdigest()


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
            columns = {
                row["name"] for row in self._conn.execute("PRAGMA table_info(drafts)")
            }
            additions = {
                "revision": "INTEGER NOT NULL DEFAULT 1",
                "content_hash": "TEXT NOT NULL DEFAULT ''",
                "confirmed_by": "TEXT",
                "confirmed_revision": "INTEGER",
                "confirmed_content_hash": "TEXT",
                "written_by": "TEXT",
                "written_revision": "INTEGER",
                "written_content_hash": "TEXT",
                "verification": "TEXT",
                "oit_record_id": "TEXT",
            }
            for name, declaration in additions.items():
                if name not in columns:
                    self._conn.execute(f"ALTER TABLE drafts ADD COLUMN {name} {declaration}")
            rows = self._conn.execute(
                "SELECT * FROM drafts WHERE content_hash=''"
            ).fetchall()
            for row in rows:
                digest = _content_hash(
                    row["roomid"], row["source_msgid"], row["customer_id"],
                    json.loads(row["items"]), row["price_basis"], row["note"],
                )
                self._conn.execute(
                    "UPDATE drafts SET content_hash=? WHERE id=?", (digest, row["id"])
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

    def create(self, owner: str, roomid: str, source_msgid: str, customer_id: str,
               items: list[dict], price_basis: str, note: str) -> dict:
        needs_pricing = any(i.get("unit_price") is None for i in items)
        status = "needs_pricing" if needs_pricing else "pending"
        draft_id = uuid.uuid4().hex
        digest = _content_hash(roomid, source_msgid, customer_id, items, price_basis, note)
        now = int(time.time() * 1000)
        with self._lock:
            cur = self._conn.execute(
                """INSERT OR IGNORE INTO drafts
                   (id, owner, roomid, source_msgid, customer_id, items, price_basis,
                    note, status, revision, content_hash, created_at, updated_at)
                   VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)""",
                (draft_id, owner, roomid, source_msgid, customer_id,
                 json.dumps(items, ensure_ascii=False), price_basis, note, status,
                 1, digest, now, now),
            )
            self._conn.commit()
            if cur.rowcount == 0:
                return {"status": "duplicate"}  # 不泄露既有草稿内容
            return {
                "status": status, "draft_id": draft_id,
                "revision": 1, "content_hash": digest,
            }

    def list(self, owner: str, status: Optional[str] = None) -> list[dict]:
        sql = ("SELECT id, roomid, source_msgid, customer_id, status, order_no,"
               " revision, content_hash, created_at, updated_at FROM drafts WHERE owner=?")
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
            revision = row["revision"] + 1
            digest = _content_hash(
                row["roomid"], row["source_msgid"], customer_id, items, price_basis, note,
            )
            self._conn.execute(
                """UPDATE drafts SET customer_id=?, items=?, price_basis=?, note=?,
                   status=?, revision=?, content_hash=?, confirmed_by=NULL,
                   confirmed_revision=NULL, confirmed_content_hash=NULL, updated_at=? WHERE id=?""",
                (customer_id, json.dumps(items, ensure_ascii=False), price_basis,
                 note, status, revision, digest, int(time.time() * 1000), draft_id),
            )
            self._conn.commit()
            return {
                "status": status, "draft_id": draft_id,
                "revision": revision, "content_hash": digest,
            }

    def reject(self, owner: str, draft_id: str) -> Optional[dict]:
        return self._transition(owner, draft_id, {"pending", "needs_pricing"}, "rejected")

    def confirm(self, owner: str, draft_id: str, revision: int,
                content_hash: str) -> Optional[dict]:
        """本人确认必须绑定实际审过的版本；修改后旧确认自动失效。"""
        with self._lock:
            row = self._owned(owner, draft_id)
            if row is None:
                return None
            if row["status"] == "needs_pricing":
                return {"error": "pricing_required"}
            if row["status"] != "pending":
                return None
            if row["revision"] != revision or row["content_hash"] != content_hash:
                return {"error": "confirmation_stale"}
            self._conn.execute(
                """UPDATE drafts SET status='approved', confirmed_by=?,
                   confirmed_revision=?, confirmed_content_hash=?, updated_at=? WHERE id=?""",
                (owner, revision, content_hash, int(time.time() * 1000), draft_id),
            )
            self._conn.commit()
            items = json.loads(row["items"])
            result = {
                "status": "approved", "draft_id": draft_id,
                "roomid": row["roomid"], "source_msgid": row["source_msgid"],
                "customer_id": row["customer_id"], "items": items, "note": row["note"],
                "revision": revision, "content_hash": content_hash, "confirmed_by": owner,
            }
            if len(items) == 1 and items[0].get("buckets") is not None:
                item = items[0]
                result["oit_values"] = {
                    "customerId": row["customer_id"], "productId": item["product_id"],
                    "spec": item["spec"], "unitPriceYuan": item["unit_price"],
                    "buckets": item["buckets"],
                }
            return result

    def mark_written(self, owner: str, draft_id: str, order_no: str, revision: int,
                     content_hash: str, verification: str, oit_record_id: str) -> Optional[dict]:
        """approved 须 OIT 回读确证；unknown 须人工在 OIT 核实，均绑定当前版本。"""
        with self._lock:
            row = self._owned(owner, draft_id)
            if row is None or row["status"] not in ("approved", "unknown"):
                return None
            if row["revision"] != revision or row["content_hash"] != content_hash:
                return {"error": "confirmation_stale"}
            if row["status"] == "approved" and verification != "oit_readback":
                return {"error": "oit_readback_required"}
            if row["status"] == "unknown" and verification != "manual_verified":
                return {"error": "manual_verification_required"}
            self._conn.execute(
                """UPDATE drafts SET status='done', order_no=?, written_by=?,
                   written_revision=?, written_content_hash=?, verification=?,
                   oit_record_id=?, updated_at=? WHERE id=?""",
                (order_no, owner, revision, content_hash, verification,
                 oit_record_id, int(time.time() * 1000), draft_id),
            )
            self._conn.commit()
            return {
                "status": "done", "draft_id": draft_id, "order_no": order_no,
                "revision": revision, "content_hash": content_hash,
                "verified_by": owner, "verification": verification,
                "oit_record_id": oit_record_id,
            }

    def mark_unknown(self, owner: str, draft_id: str) -> Optional[dict]:
        """OIT 写入结果不明：标 unknown，禁止自动重放，等待人工核实。"""
        return self._transition(owner, draft_id, {"approved"}, "unknown")

    def mark_quote_conflict(self, owner: str, draft_id: str) -> Optional[dict]:
        """服务端报价/规格冲突：作废旧确认，必须重新询价并再次人工确认。"""
        with self._lock:
            row = self._owned(owner, draft_id)
            if row is None or row["status"] != "approved":
                return None
            self._conn.execute(
                """UPDATE drafts SET status='needs_pricing', confirmed_by=NULL,
                   confirmed_revision=NULL, confirmed_content_hash=NULL, updated_at=? WHERE id=?""",
                (int(time.time() * 1000), draft_id),
            )
            self._conn.commit()
            return {"status": "needs_pricing", "draft_id": draft_id}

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
        "revision": row["revision"],
        "content_hash": row["content_hash"],
        "confirmed_by": row["confirmed_by"],
        "confirmed_revision": row["confirmed_revision"],
        "confirmed_content_hash": row["confirmed_content_hash"],
        "written_by": row["written_by"],
        "written_revision": row["written_revision"],
        "written_content_hash": row["written_content_hash"],
        "verification": row["verification"],
        "oit_record_id": row["oit_record_id"],
        "created_at": row["created_at"],
        "updated_at": row["updated_at"],
    }
