"""#218 × #212：使用 #212 实际分类代码，验证只有 selected 进入开单草稿。

WECOM_212_SOURCE 指向含 sender_group 实现的 plugins/wecom 目录；不修改该目录。
"""
from __future__ import annotations

import asyncio
import json
import os
import sqlite3
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

from e2e_order import ITEMS, build_zip, data_of, find_plugin_root, safe_extract_zip, zipfile  # noqa: E402
from qwenpaw.plugins.testing import PluginTestHost  # noqa: E402

WECOM_SOURCE = Path(os.environ.get("WECOM_212_SOURCE", ""))
if not (WECOM_SOURCE / "wecom_core" / "store.py").is_file():
    raise SystemExit("WECOM_212_SOURCE must point to the #212 plugins/wecom directory")
sys.path.insert(0, str(WECOM_SOURCE))

from wecom_core.config import parse_settings  # noqa: E402
from wecom_core.query import get_messages, search  # noqa: E402
from wecom_core.store import Store as WeComStore  # noqa: E402

ROOM = "room-synth-selected"
CORP = "corp-synth"
DS = "ds-synth"
CLERK = "clerk-synth-order"


def record(msgid, sender, offset, text="华兴贸易 A 货 3 桶"):
    return {
        "msgid": msgid, "roomid": ROOM, "corpid": CORP, "msgtime": 1700000000000 + offset,
        "msgtype": "text", "seq": offset, "version": "v1", "from": sender,
        "text": {"content": text},
    }


async def run():
    root_tmp = tempfile.TemporaryDirectory(prefix="order-selected-")
    root = Path(root_tmp.name)
    wc_store = WeComStore(str(root / "wecom.db"))
    try:
        settings = parse_settings({
            "datasets": [{
                "id": DS, "corpid": CORP, "scopes": [ROOM], "sender_ids": ["sales-user-1"],
                "persist_body": True, "persist_fields": ["text"], "visible_fields": ["text"],
                "source": {"base_url": "http://127.0.0.1:1"},
            }],
            "read_grants": {CLERK: [{"dataset_id": DS, "corpid": CORP, "rooms": [ROOM]}]},
        })
        ds = settings.datasets[0]
        wc_store.start_run("run-synth", DS, "scope")
        counts = {"inserted": 0, "updated": 0, "duplicate": 0}
        wc_store.commit_batch(ds, "scope", "run-synth", [
            record("m-selected", "sales-user-1", 0),
            record("m-other", "sales-user-2", 1),
            record("m-missing", None, 2),
        ], "3", counts)
        conn = sqlite3.connect(root / "wecom.db")
        conn.execute("""INSERT INTO records
            (dataset_id,corpid,msgid,seq,roomid,msgtime,msgtype,sender_group,
             source_version,payload,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)""", (
            DS, CORP, "m-history", 4, ROOM, 1700000000003, "text", "unknown", "v1",
            '{"text":"华兴贸易 A 货 3 桶"}', 1,
        ))
        conn.commit()
        conn.close()

        selected = search(CLERK, {"sender_group": "selected"}, settings, wc_store)["items"]
        others = search(CLERK, {"sender_group": "other"}, settings, wc_store)["items"]
        unknown = search(CLERK, {"sender_group": "unknown"}, settings, wc_store)["items"]
        context = get_messages(CLERK, {
            "roomid": ROOM, "sender_group": "selected",
        }, settings, wc_store)["items"]
        assert [i["msgid"] for i in selected] == ["m-selected"]
        assert sorted(i["msgid"] for i in others) == ["m-missing", "m-other"]
        assert [i["msgid"] for i in unknown] == ["m-history"]
        assert [i["msgid"] for i in context] == ["m-selected"]
        assert all("from" not in i["fields"] for i in context)

        stage = root / "extract"
        stage.mkdir()
        with zipfile.ZipFile(build_zip()) as zf:
            safe_extract_zip(zf, stage)
        plugin_dir = find_plugin_root(stage)
        async with PluginTestHost(root / "order-host") as host:
            assert (await host.install(plugin_dir, config={})).ok
            for item in selected:
                assert item["sender_group"] == "selected"
                created = await host.call_tool("order_create", {
                    "roomid": item["roomid"], "source_msgid": item["msgid"],
                    "customer_id": "C-SYNTH", "items": ITEMS,
                    "price_basis": "oit:synthetic", "note": "selected 合成报单",
                }, user_id=CLERK)
                assert not created.is_error and data_of(created)["status"] == "pending"
            replay = await host.call_tool("order_create", {
                "roomid": ROOM, "source_msgid": "m-selected", "customer_id": "C-SYNTH",
                "items": ITEMS,
            }, user_id=CLERK)
            assert data_of(replay) == {"status": "duplicate"}
            listed = data_of(await host.call_tool("order_list", {}, user_id=CLERK))["drafts"]
            assert len(listed) == 1 and listed[0]["source_msgid"] == "m-selected"

        print(json.dumps({
            "overall": "PASS", "classification_implementation": str(WECOM_SOURCE),
            "selected_count": len(selected), "other_count": len(others),
            "unknown_count": len(unknown), "order_drafts_created": len(listed),
            "non_selected_order_drafts": 0, "selected_replay_dedup": True,
        }, ensure_ascii=False, indent=2))
    finally:
        wc_store.close()
        root_tmp.cleanup()


if __name__ == "__main__":
    asyncio.run(run())
