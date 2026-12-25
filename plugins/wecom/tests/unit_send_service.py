"""#211 独立发送授权、业务键送达核验与中心去重回归（合成数据）。"""
from __future__ import annotations

import asyncio
import sys
import tempfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from wecom_core.authz import AccessDenied  # noqa: E402
from wecom_core.service import WeComService  # noqa: E402
from wecom_core.store import Store  # noqa: E402

CHECKS = []


def check(name, ok):
    CHECKS.append((name, bool(ok)))
    print(f"{'PASS' if ok else 'FAIL'} {name}")


class Config:
    def __init__(self, raw):
        self.raw = raw

    def get(self, key, default=None):
        return self.raw.get(key, default)

    def secret(self, key):
        return None


def raw_settings():
    return {
        "datasets": [{
            "id": "D1", "corpid": "C1", "scopes": ["R1", "R2"],
            "persist_body": True, "persist_fields": ["text"],
            "source": {"type": "http", "base_url": "http://127.0.0.1/mock"},
        }],
        "sync_grants": {"sync-only": ["D1"]},
        "read_grants": {"read-only": [{"dataset_id": "D1", "corpid": "C1", "rooms": ["R1"]}]},
        "send_grants": {"sender": ["R1"], "other-sender": ["R1"]},
        "outbound": {"enabled": True, "targets": [{"roomid": "R1", "secret_ref": "WH_R1"}]},
    }


async def denied(service, uid, name, args):
    try:
        await service.invoke(uid, name, args)
    except AccessDenied:
        return True
    return False


async def run(tmp):
    config = Config(raw_settings())
    store = Store(str(tmp / "central.db"))
    service = WeComService(config, store)
    try:
        args = {"roomid": "R1", "text": "合成报价", "kind": "quote", "source_key": "msg-1"}
        check("sync_right_does_not_grant_send", await denied(service, "sync-only", "wecom_send", args))
        check("read_right_does_not_grant_send", await denied(service, "read-only", "wecom_send", args))
        check("cross_room_send_denied", await denied(service, "sender", "wecom_send", dict(args, roomid="R2")))
        check("unknown_user_send_denied", await denied(service, "outsider", "wecom_send", args))

        queued = await service.invoke("sender", "wecom_send", args)
        check("send_returns_business_key_and_pending", queued["status"] == "queued"
              and queued["source_key"] == "msg-1" and queued["delivery_status"] == "pending")
        entry = store.get_outbox("msg-1", "quote", "R1")
        store.mark_outbox([entry["id"]], "sent")
        duplicate = await service.invoke("other-sender", "wecom_send", args)
        check("duplicate_does_not_masquerade_as_sent", duplicate["status"] == "duplicate"
              and duplicate["delivery_status"] == "sent")
        delivered = await service.invoke("sender", "wecom_send_status", {
            "roomid": "R1", "kind": "quote", "source_key": "msg-1",
        })
        check("controlled_status_confirms_actual_delivery", delivered["status"] == "sent"
              and delivered["source_key"] == "msg-1" and "body" not in delivered)
        check("status_requires_send_grant", await denied(service, "read-only", "wecom_send_status", {
            "roomid": "R1", "kind": "quote", "source_key": "msg-1",
        }))

        config.raw["send_grants"] = {}
        check("revocation_denies_send_and_status",
              await denied(service, "sender", "wecom_send", args)
              and await denied(service, "sender", "wecom_send_status", {
                  "roomid": "R1", "kind": "quote", "source_key": "msg-1",
              }))
    finally:
        service.stop()
        store.close()

    # 两个独立服务实例共享中心库时，同一业务键也只能入队一次。
    shared = Store(str(tmp / "shared.db"))
    first = WeComService(Config(raw_settings()), shared)
    second = WeComService(Config(raw_settings()), shared)
    try:
        args = {"roomid": "R1", "text": "合成回执", "kind": "order_receipt", "source_key": "msg-shared"}
        a, b = await asyncio.gather(first.invoke("sender", "wecom_send", args),
                                    second.invoke("other-sender", "wecom_send", args))
        check("central_business_key_deduplicates_across_instances",
              sorted([a["status"], b["status"]]) == ["duplicate", "queued"]
              and shared.outbox_summary()["pending"] == 1)
    finally:
        first.stop()
        second.stop()
        shared.close()


def main():
    with tempfile.TemporaryDirectory(prefix="wecom-send-service-") as td:
        asyncio.run(run(Path(td)))
    failed = [name for name, ok in CHECKS if not ok]
    print(f"total={len(CHECKS)} failed={len(failed)}")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
