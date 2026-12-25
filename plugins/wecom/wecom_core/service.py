"""六个工具的共享业务入口；独立实例或受信 Hub 中心端持有同一套职责。"""
from __future__ import annotations

import hashlib
import json
import logging
import os

from .authz import AccessDenied, check_sync_target, sync_dataset_ids
from .config import parse_settings
from .outbound import ACK_TEXT, MAX_TEXT_BYTES, OutboundSender
from .query import get_messages, search
from .scheduler import Scheduler
from .sync import SyncManager

logger = logging.getLogger("wecom.outbound")


class ServiceError(Exception):
    def __init__(self, payload: dict):
        self.payload = payload
        super().__init__(payload.get("error") or payload.get("status"))


class WeComService:
    def __init__(self, config, store, sync_manager=None):
        self.config = config
        self.store = store
        self.sync_manager = sync_manager or SyncManager()
        self.scheduler = Scheduler(
            self.sync_manager, self.settings, lambda: self.store,
            self.resolve_token, on_run=self._on_scheduled_run,
        )
        self.sender = OutboundSender(
            lambda: self.store, self.settings, self.resolve_secret,
        )

    def settings(self):
        return parse_settings({
            k: self.config.get(k)
            for k in (
                "datasets", "sync_grants", "read_grants", "send_grants",
                "schedule", "outbound",
            )
        })

    def resolve_token(self, ds):
        if getattr(ds, "source_type", "http") == "sdk":
            try:
                secret = self.config.secret("archive_secret")
            except Exception:
                secret = None
            if secret:
                return secret
            return os.environ.get(ds.secret_env or "WECOM_ARCHIVE_SECRET")
        try:
            secret = self.config.secret("source_token")
        except Exception:
            secret = None
        if secret:
            return secret
        if ds.token_env:
            return os.environ.get(ds.token_env)
        return None

    def resolve_secret(self, ref):
        try:
            secret = self.config.secret(ref)
        except Exception:
            secret = None
        return secret or os.environ.get(ref)

    def start(self):
        self.scheduler.start()
        self.sender.start()

    async def _on_scheduled_run(self, ds, result):
        if result.get("status") != "succeeded":
            return
        settings = self.settings()
        if not (settings.outbound.enabled and settings.outbound.auto_ack):
            return
        run_id = result.get("run_id")
        if not run_id:
            return
        run = self.store.get_run(run_id, [ds.id])
        if run is None:
            return
        rows = self.store.query_records(
            "SELECT roomid, payload FROM records WHERE dataset_id=? AND updated_at>=?",
            (ds.id, run["started_at"]),
        )
        rooms = set()
        for row in rows:
            try:
                text = str(json.loads(row["payload"]).get("text", ""))
            except Exception:
                text = ""
            if text.strip() == ACK_TEXT:
                continue
            if settings.outbound.target_for(row["roomid"]) is not None:
                rooms.add(row["roomid"])
        for roomid in sorted(rooms):
            self.store.enqueue_outbox(f"{run_id}:{roomid}", "ack", roomid, ACK_TEXT)

    async def invoke(self, uid: str, name: str, arguments: dict) -> dict:
        if self.sync_manager.stopping:
            raise ServiceError({"error": "plugin_not_ready"})
        settings = self.settings()
        if name == "wecom_sync":
            if not isinstance(arguments, dict) or any(k not in {"dataset_id"} for k in arguments):
                raise AccessDenied()
            ds_id = arguments.get("dataset_id")
            if ds_id is not None and (not isinstance(ds_id, str) or not ds_id):
                raise AccessDenied()
            if not settings.datasets:
                raise ServiceError({
                    "status": "config_missing", "run_id": None,
                    "failed_stage": "config", "error_code": "datasets_not_configured",
                    "hint": "请管理员先配置 datasets 与授权范围后再触发同步",
                })
            datasets = check_sync_target(uid, ds_id, settings)
            results = await self.sync_manager.run(datasets, self.store, self.resolve_token)
            return results[0] if len(results) == 1 else {"status": "multi", "runs": results}
        if name == "wecom_sync_status":
            if not isinstance(arguments, dict) or any(k not in {"run_id"} for k in arguments):
                raise AccessDenied()
            run_id = arguments.get("run_id")
            if run_id is not None and (not isinstance(run_id, str) or not run_id):
                raise AccessDenied()
            allowed = sync_dataset_ids(uid, settings)
            if not allowed:
                raise AccessDenied()
            run = (
                self.store.get_run(run_id, allowed)
                if run_id is not None
                else self.store.latest_run(allowed)
            )
            if run is None and run_id is not None:
                raise AccessDenied()
            return {
                "run": run,
                "scheduler": self.scheduler.snapshot(settings),
                "outbound": {
                    "enabled": settings.outbound.enabled,
                    "auto_ack": settings.outbound.auto_ack,
                    "target_count": len(settings.outbound.targets),
                    "outbox": self.store.outbox_summary(),
                },
            }
        if name == "wecom_search":
            return search(uid, arguments, settings, self.store)
        if name == "wecom_get_messages":
            return get_messages(uid, arguments, settings, self.store)
        if name == "wecom_send":
            return self._send(uid, arguments, settings)
        if name == "wecom_send_status":
            return self._send_status(uid, arguments, settings)
        raise AccessDenied()

    def _send(self, uid, arguments, settings):
        allowed_keys = {"roomid", "text", "source_key", "kind"}
        if not isinstance(arguments, dict) or any(k not in allowed_keys for k in arguments):
            raise AccessDenied()
        roomid = arguments.get("roomid")
        text = arguments.get("text")
        kind = arguments.get("kind", "message")
        source_key = arguments.get("source_key")
        if (
            not isinstance(roomid, str) or not roomid
            or not isinstance(text, str) or not text.strip()
            or kind not in {"message", "quote", "order_receipt"}
            or (source_key is not None and (not isinstance(source_key, str) or not source_key))
        ):
            raise AccessDenied()
        if len(text.encode("utf-8")) > MAX_TEXT_BYTES:
            raise ServiceError({
                "status": "rejected", "error_code": "text_too_long",
                "hint": "文本超长已拒绝，请精简后重试，不会静默截断",
            })
        if (
            roomid not in settings.send_grants.get(uid, [])
            or not settings.outbound.enabled
            or settings.outbound.target_for(roomid) is None
        ):
            raise AccessDenied()
        key = source_key or hashlib.sha256(
            f"{roomid}:{kind}:{text}".encode("utf-8")
        ).hexdigest()
        inserted = self.store.enqueue_outbox(key, kind, roomid, text)
        entry = self.store.get_outbox(key, kind, roomid)
        logger.info(
            "wecom_send uid=%s roomid=%s kind=%s chars=%d queued=%s",
            uid, roomid, kind, len(text), inserted,
        )
        return {
            "status": "queued" if inserted else "duplicate",
            "delivery_status": entry["status"],
            "roomid": roomid, "kind": kind, "source_key": key,
        }

    def _send_status(self, uid, arguments, settings):
        allowed_keys = {"roomid", "source_key", "kind"}
        if not isinstance(arguments, dict) or any(k not in allowed_keys for k in arguments):
            raise AccessDenied()
        roomid = arguments.get("roomid")
        kind = arguments.get("kind")
        source_key = arguments.get("source_key")
        if (
            not isinstance(roomid, str) or not roomid
            or not isinstance(kind, str) or kind not in {"message", "quote", "order_receipt"}
            or not isinstance(source_key, str) or not source_key
            or roomid not in settings.send_grants.get(uid, [])
        ):
            raise AccessDenied()
        entry = self.store.get_outbox(source_key, kind, roomid)
        if entry is None:
            raise AccessDenied()
        return {
            "status": entry["status"],
            "roomid": roomid, "kind": kind, "source_key": source_key,
            "attempts": entry["attempts"], "error_code": entry["last_error"],
        }

    def stop(self):
        self.scheduler.stop()
        self.sender.stop()
        self.sync_manager.stop()
