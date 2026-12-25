"""四个工具的共享业务入口；由个人独立运行时或受信 Hub 中心端持有。"""
from __future__ import annotations

import os

from .authz import AccessDenied, check_sync_target, sync_dataset_ids
from .config import parse_settings
from .query import get_messages, search
from .sync import SyncManager


class ServiceError(Exception):
    def __init__(self, payload: dict):
        self.payload = payload
        super().__init__(payload.get("error") or payload.get("status"))


class WeComService:
    def __init__(self, config, store, sync_manager=None):
        self.config = config
        self.store = store
        self.sync_manager = sync_manager or SyncManager()

    def settings(self):
        return parse_settings({
            k: self.config.get(k)
            for k in ("datasets", "sync_grants", "read_grants")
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
            return {"run": run}
        if name == "wecom_search":
            return search(uid, arguments, settings, self.store)
        if name == "wecom_get_messages":
            return get_messages(uid, arguments, settings, self.store)
        raise AccessDenied()

    def stop(self):
        self.sync_manager.stop()
