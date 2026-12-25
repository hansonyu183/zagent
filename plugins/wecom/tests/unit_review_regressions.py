"""PR #203 评审问题的聚焦回归测试（仅合成数据）。"""
from __future__ import annotations

import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from wecom_core.authz import AccessDenied  # noqa: E402
from wecom_core.config import parse_settings  # noqa: E402
from wecom_core.query import get_messages, search  # noqa: E402
from wecom_core.store import Store  # noqa: E402


def dataset(ds_id="ds-1", corpid="corp-1", visible_fields=None):
    return {
        "id": ds_id,
        "corpid": corpid,
        "scopes": ["room-A", "room-B"],
        "persist_body": True,
        "persist_fields": ["from", "text"],
        "visible_fields": visible_fields or ["text"],
        "source": {"base_url": "http://127.0.0.1:18080"},
    }


def message(msgid="m-1", roomid="room-A", body="SYNTH-BODY-MARKER", sender="sender-visible"):
    return {
        "msgid": msgid,
        "roomid": roomid,
        "corpid": "corp-1",
        "msgtime": 1700000000000,
        "msgtype": "text",
        "seq": 1,
        "version": "v1",
        "from": sender,
        "text": {"content": body},
    }


class ReviewRegressionTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(ignore_cleanup_errors=True)
        self.addCleanup(self.tmp.cleanup)
        self.db = str(Path(self.tmp.name) / "wecom.db")

    def write(self, store, ds, records):
        counts = {"inserted": 0, "updated": 0, "duplicate": 0}
        run_id = f"run-{ds.id}"
        store.start_run(run_id, ds.id, "scope")
        store.commit_batch(ds, "scope", run_id, records, "1", counts)

    def test_search_never_matches_or_summarizes_hidden_text(self):
        settings = parse_settings({
            "datasets": [dataset(visible_fields=["from"])],
            "read_grants": {
                "reader": [{"dataset_id": "ds-1", "corpid": "corp-1", "rooms": []}],
            },
        })
        store = Store(self.db)
        self.addCleanup(store.close)
        self.write(store, settings.datasets[0], [message()])

        hidden_hit = search("reader", {"keyword": "SYNTH-BODY-MARKER"}, settings, store)
        self.assertEqual(hidden_hit["items"], [])

        visible_hit = search("reader", {"keyword": "sender-visible"}, settings, store)
        self.assertEqual(len(visible_hit["items"]), 1)
        self.assertNotIn("SYNTH-BODY-MARKER", visible_hit["items"][0]["summary"])
        messages = get_messages("reader", {"roomid": "room-A"}, settings, store)
        self.assertNotIn("text", messages["items"][0]["fields"])

    def test_search_matches_and_summarizes_authorized_text(self):
        settings = parse_settings({
            "datasets": [dataset(visible_fields=["text"])],
            "read_grants": {
                "reader": [{"dataset_id": "ds-1", "corpid": "corp-1", "rooms": []}],
            },
        })
        store = Store(self.db)
        self.addCleanup(store.close)
        self.write(store, settings.datasets[0], [message()])

        result = search("reader", {"keyword": "SYNTH-BODY-MARKER"}, settings, store)
        self.assertEqual(len(result["items"]), 1)
        self.assertIn("SYNTH-BODY-MARKER", result["items"][0]["summary"])

    def test_read_rooms_requires_an_explicit_valid_array(self):
        grants = {
            "string": [{"dataset_id": "ds-1", "corpid": "corp-1", "rooms": "room-A"}],
            "missing": [{"dataset_id": "ds-1", "corpid": "corp-1"}],
            "invalid-item": [
                {"dataset_id": "ds-1", "corpid": "corp-1", "rooms": ["room-A", 7]},
            ],
            "all": [{"dataset_id": "ds-1", "corpid": "corp-1", "rooms": []}],
            "one": [{"dataset_id": "ds-1", "corpid": "corp-1", "rooms": ["room-A"]}],
        }
        settings = parse_settings({"datasets": [dataset()], "read_grants": grants})
        store = Store(self.db)
        self.addCleanup(store.close)
        self.write(store, settings.datasets[0], [
            message("m-A", "room-A"),
            message("m-B", "room-B"),
        ])

        for user_id in ("string", "missing", "invalid-item"):
            with self.subTest(user_id=user_id):
                with self.assertRaises(AccessDenied):
                    search(user_id, {}, settings, store)
                with self.assertRaises(AccessDenied):
                    get_messages(user_id, {"roomid": "room-A"}, settings, store)

        self.assertEqual(len(search("all", {}, settings, store)["items"]), 2)
        one = search("one", {}, settings, store)
        self.assertEqual([i["roomid"] for i in one["items"]], ["room-A"])
        with self.assertRaises(AccessDenied):
            search("one", {"roomid": "room-B"}, settings, store)
        with self.assertRaises(AccessDenied):
            get_messages("one", {"roomid": "room-B"}, settings, store)

    def test_same_time_and_msgid_across_corps_paginate_without_loss(self):
        settings = parse_settings({
            "datasets": [
                dataset("ds-1", "corp-1"),
                dataset("ds-2", "corp-2"),
            ],
            "read_grants": {
                "reader": [
                    {"dataset_id": "ds-1", "corpid": "corp-1", "rooms": []},
                    {"dataset_id": "ds-2", "corpid": "corp-2", "rooms": []},
                ],
            },
        })
        store = Store(self.db)
        self.addCleanup(store.close)
        first = message("m-shared", "room-A", "SYNTH-CORP-1")
        second = message("m-shared", "room-A", "SYNTH-CORP-2")
        second["corpid"] = "corp-2"
        self.write(store, settings.datasets[0], [first])
        self.write(store, settings.datasets[1], [second])

        def keys(items):
            return [(i["dataset_id"], i["corpid"], i["msgid"]) for i in items]

        expected_search = keys(search("reader", {"page_size": 50}, settings, store)["items"])
        page1 = search("reader", {"page_size": 1}, settings, store)
        self.assertIsNotNone(page1["next_cursor"])
        page2 = search("reader", {
            "page_size": 1, "cursor": page1["next_cursor"],
        }, settings, store)
        self.assertEqual(keys(page1["items"] + page2["items"]), expected_search)
        self.assertIsNone(page2["next_cursor"])

        expected_messages = keys(get_messages(
            "reader", {"roomid": "room-A", "page_size": 50}, settings, store,
        )["items"])
        messages1 = get_messages("reader", {"roomid": "room-A", "page_size": 1}, settings, store)
        self.assertIsNotNone(messages1["next_cursor"])
        messages2 = get_messages("reader", {
            "roomid": "room-A", "page_size": 1, "cursor": messages1["next_cursor"],
        }, settings, store)
        self.assertEqual(keys(messages1["items"] + messages2["items"]), expected_messages)
        self.assertIsNone(messages2["next_cursor"])


if __name__ == "__main__":
    unittest.main()
