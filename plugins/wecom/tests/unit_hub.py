"""Hub 中心端权限、共享存储与撤权回归（全部使用合成数据）。"""
from __future__ import annotations

import asyncio
import copy
import json
import os
import site
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
PLUGIN_DIR = HERE.parent
SOURCE = Path(os.environ.get("QWENPAW_SOURCE", ""))
for candidate in (SOURCE / "src", SOURCE):
    if candidate.is_dir() and (candidate / "qwenpaw").is_dir():
        sys.path.insert(0, str(candidate))
        break
site.addsitedir(r"D:/Program Files/QwenPaw Desktop/binaries/channel-runtime/site")
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(PLUGIN_DIR))
sys.path.insert(0, str(PLUGIN_DIR.parent))

from e2e import TOKEN, MockWeComServer, dump_all, make_ds, msg  # noqa: E402
from qwenpaw.hub.control_app import create_hub_app  # noqa: E402
from wecom_hub.control import WeComControl  # noqa: E402

DENIED = {"error": "access_denied"}


async def main():
    mock = MockWeComServer()
    state = mock.state("hub")
    state.expected_token = TOKEN
    state.pages = [{"items": [
        msg("hub-1", "room-a", "SYNTH-HUB-one", 1_700_000_000_001),
        msg("hub-2", "room-a", "SYNTH-HUB-two", 1_700_000_000_002),
        msg("hub-3", "room-b", "SYNTH-HUB-three", 1_700_000_000_003),
    ]}]
    mock.start()
    config = {
        "datasets": [make_ds(
            "ds-hub", "corp-hub", ["room-a", "room-b"], mock.base_url("hub"),
            visible_fields=["text"],
        )],
        "sync_grants": {"hub-a": ["ds-hub"]},
        "read_grants": {
            "hub-b": [{"dataset_id": "ds-hub", "corpid": "corp-hub", "rooms": ["room-a"]}],
        },
        "send_grants": {"hub-sender": ["room-a"]},
        "outbound": {"enabled": True, "targets": [{"roomid": "room-a", "secret_ref": "WH_A"}]},
        "outbound_secrets": {"WH_A": "http://127.0.0.1/synthetic-webhook"},
        "source_token": TOKEN,
    }
    with tempfile.TemporaryDirectory(prefix="wecom-hub-unit-") as tmp:
        root = Path(tmp)
        hub = create_hub_app(root_dir=root / "hub")
        control = WeComControl(
            hub.state.auth_service.credential_vault,
            root / "central" / "wecom.db",
        )
        try:
            control.configure(config)

            async def invoke(uid, name, args=None):
                result, is_error = await control.invoke(uid, name, args or {})
                assert TOKEN not in json.dumps(result, ensure_ascii=False)
                return result, is_error

            synced, error = await invoke("hub-a", "wecom_sync")
            assert not error and synced["inserted"] == 3, synced
            run_id = synced["run_id"]
            status, error = await invoke("hub-a", "wecom_sync_status", {"run_id": run_id})
            assert not error and status["run"]["run_id"] == run_id
            assert await invoke("hub-a", "wecom_search", {"keyword": "SYNTH-HUB"}) == (DENIED, True)
            assert await invoke("hub-a", "wecom_get_messages", {"roomid": "room-a"}) == (DENIED, True)
            assert await invoke("hub-b", "wecom_sync") == (DENIED, True)
            assert await invoke("hub-b", "wecom_sync_status") == (DENIED, True)
            assert await invoke("hub-c", "wecom_search", {"keyword": "SYNTH-HUB"}) == (DENIED, True)
            send_args = {"roomid": "room-a", "text": "合成报价", "kind": "quote", "source_key": "hub-msg-1"}
            assert await invoke("hub-a", "wecom_send", send_args) == (DENIED, True)
            assert await invoke("hub-b", "wecom_send", send_args) == (DENIED, True)
            queued, error = await invoke("hub-sender", "wecom_send", send_args)
            assert not error and queued["status"] == "queued" and queued["delivery_status"] == "pending"
            assert await invoke("hub-sender", "wecom_send", dict(send_args, roomid="room-b")) == (DENIED, True)
            delivered, error = await invoke("hub-sender", "wecom_send_status", {
                "roomid": "room-a", "kind": "quote", "source_key": "hub-msg-1",
            })
            assert not error and delivered["status"] == "pending" and "body" not in delivered
            assert await invoke("hub-b", "wecom_send_status", {
                "roomid": "room-a", "kind": "quote", "source_key": "hub-msg-1",
            }) == (DENIED, True)

            db_path = root / "central" / "wecom.db"
            baseline = dump_all(db_path)
            requests_before = len(state.requests)
            found, error = await invoke("hub-b", "wecom_search", {
                "keyword": "SYNTH-HUB", "page_size": 1,
            })
            assert not error and len(found["items"]) == 1 and found["next_cursor"]
            cursor = found["next_cursor"]
            second, error = await invoke("hub-b", "wecom_search", {
                "keyword": "SYNTH-HUB", "page_size": 1, "cursor": cursor,
            })
            assert not error and len(second["items"]) == 1
            assert found["items"][0]["msgid"] != second["items"][0]["msgid"]
            context, error = await invoke("hub-b", "wecom_get_messages", {
                "roomid": "room-a", "anchor_msgid": "hub-1", "context_after": 1,
            })
            assert not error and [x["msgid"] for x in context["items"]] == ["hub-1", "hub-2"]
            assert all(set(x["fields"]) <= {"text"} for x in context["items"])
            assert await invoke("hub-b", "wecom_get_messages", {"roomid": "room-b"}) == (DENIED, True)
            assert dump_all(db_path) == baseline, "查询不得写库或推进同步进度"
            assert len(state.requests) == requests_before, "查询不得触发拉取"

            revoked = copy.deepcopy(config)
            revoked["read_grants"] = {}
            revoked["send_grants"] = {}
            control.configure(revoked)
            for name, args in [
                ("wecom_search", {"keyword": "SYNTH-HUB", "cursor": cursor}),
                ("wecom_search", {"keyword": "SYNTH-HUB"}),
                ("wecom_get_messages", {"roomid": "room-a", "anchor_msgid": "hub-1"}),
            ]:
                assert await invoke("hub-b", name, args) == (DENIED, True)
            assert await invoke("hub-sender", "wecom_send_status", {
                "roomid": "room-a", "kind": "quote", "source_key": "hub-msg-1",
            }) == (DENIED, True)
            assert dump_all(db_path) == baseline
            assert len(state.requests) == requests_before
            print("HUB CONTROL REGRESSION: PASS")
        finally:
            control.close()
            mock.stop()


if __name__ == "__main__":
    asyncio.run(main())
