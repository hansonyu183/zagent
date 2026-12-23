"""指定用户消息分类的配置、迁移与持久化测试（仅合成数据）。"""
from __future__ import annotations

import json
import sqlite3
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from wecom_core.config import parse_settings  # noqa: E402
from wecom_core.store import Store  # noqa: E402


def raw_dataset(sender_ids=None):
    ds = {
        "id": "ds-1",
        "corpid": "corp-1",
        "scopes": ["room-1"],
        "persist_body": True,
        "persist_fields": ["text"],
        "source": {"base_url": "http://127.0.0.1:18080"},
    }
    if sender_ids is not None:
        ds["sender_ids"] = sender_ids
    return ds


def message(msgid="m-1", sender="user-1", version="v1", msgtime=1700000000000):
    return {
        "msgid": msgid,
        "roomid": "room-1",
        "corpid": "corp-1",
        "msgtime": msgtime,
        "msgtype": "text",
        "seq": msgtime % 100000,
        "version": version,
        "from": sender,
        "text": {"content": "SYNTH"},
    }


class SenderGroupTests(unittest.TestCase):
    def test_parse_sender_ids(self):
        parsed = parse_settings({"datasets": [raw_dataset(["user-2", "user-1", "user-2"])]})
        self.assertEqual(getattr(parsed.datasets[0], "sender_ids", None), ("user-1", "user-2"))
        for invalid in ("user-1", [""], ["user-1", 2], [False]):
            with self.subTest(invalid=invalid):
                ds = parse_settings({"datasets": [raw_dataset(invalid)]}).datasets[0]
                self.assertEqual(ds.raw_error, "sender_ids_invalid")

    def test_insert_groups_and_preserve_history(self):
        with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as tmp:
            db = str(Path(tmp) / "wecom.db")
            store = Store(db)
            self.addCleanup(store.close)
            ds = parse_settings({"datasets": [raw_dataset(["user-1"])]}).datasets[0]
            counts = {"inserted": 0, "updated": 0, "duplicate": 0}
            store.start_run("run-1", ds.id, "scope")
            store.commit_batch(ds, "scope", "run-1", [
                message("m-selected", "user-1"),
                message("m-other", "user-2", msgtime=1700000000001),
                message("m-missing", None, msgtime=1700000000002),
            ], "1", counts)
            rows = {r["msgid"]: r for r in store.query_records(
                "SELECT * FROM records", ())}
            self.assertEqual(rows["m-selected"].get("sender_group"), "selected")
            self.assertEqual(rows["m-other"].get("sender_group"), "other")
            self.assertEqual(rows["m-missing"].get("sender_group"), "other")
            self.assertNotIn("from", json.loads(rows["m-selected"]["payload"]))

            changed = parse_settings({"datasets": [raw_dataset(["user-2"])]}).datasets[0]
            store.start_run("run-2", changed.id, "scope")
            store.commit_batch(changed, "scope", "run-2", [
                message("m-selected", "user-1", "v2"),
                message("m-other", "user-2", "v2", msgtime=1700000000001),
            ], "2", counts)
            rows = {r["msgid"]: r for r in store.query_records(
                "SELECT * FROM records", ())}
            self.assertEqual(rows["m-selected"].get("sender_group"), "selected")
            self.assertEqual(rows["m-other"].get("sender_group"), "other")

    def test_legacy_rows_migrate_to_unknown(self):
        with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as tmp:
            db = str(Path(tmp) / "wecom.db")
            conn = sqlite3.connect(db)
            conn.execute("""CREATE TABLE records (
                dataset_id TEXT NOT NULL, corpid TEXT NOT NULL, msgid TEXT NOT NULL,
                seq INTEGER, roomid TEXT NOT NULL, msgtime INTEGER NOT NULL,
                msgtype TEXT NOT NULL, source_version TEXT NOT NULL,
                payload TEXT NOT NULL, updated_at INTEGER NOT NULL,
                PRIMARY KEY (dataset_id, corpid, msgid))""")
            conn.execute("INSERT INTO records VALUES (?,?,?,?,?,?,?,?,?,?)", (
                "ds-1", "corp-1", "m-old", 1, "room-1", 1, "text", "v1", "{}", 1))
            conn.commit()
            conn.close()

            store = Store(db)
            self.addCleanup(store.close)
            row = store.query_records("SELECT * FROM records WHERE msgid='m-old'", ())[0]
            self.assertEqual(row.get("sender_group"), "unknown")


if __name__ == "__main__":
    unittest.main()
