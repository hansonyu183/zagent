"""受信 Hub 中心端：独占企业配置、凭证、同步进度和消息库。"""
from __future__ import annotations

import json
import threading
from pathlib import Path

from wecom.wecom_core.authz import AccessDenied
from wecom.wecom_core.config import parse_settings
from wecom.wecom_core.service import ServiceError, WeComService
from wecom.wecom_core.store import Store

SETTINGS_KEY = {"tenant_id": "hub", "scope": "wecom", "name": "CENTRAL_SETTINGS"}
CONFIG_KEYS = {
    "datasets", "sync_grants", "read_grants", "send_grants", "schedule", "outbound",
    "outbound_secrets", "source_token", "archive_secret",
}


class CentralConfig:
    def __init__(self, control):
        self.control = control

    def get(self, key, default=None):
        return self.control.raw.get(key, default)

    def secret(self, key):
        value = self.control.raw.get(key)
        if isinstance(value, str) and value:
            return value
        secrets = self.control.raw.get("outbound_secrets")
        if isinstance(secrets, dict):
            value = secrets.get(key)
            return value if isinstance(value, str) and value else None
        return None


class WeComControl:
    def __init__(self, vault, db_path):
        self.vault = vault
        self.db_path = Path(db_path)
        self.db_path.parent.mkdir(parents=True, exist_ok=True)
        self.lock = threading.RLock()
        self.raw = self._read()
        self.store = Store(str(self.db_path))
        self.service = WeComService(CentralConfig(self), self.store)

    def _read(self):
        raw = self.vault.get(**SETTINGS_KEY)
        value = json.loads(raw) if raw else {}
        return value if isinstance(value, dict) else {}

    def configure(self, data):
        if not isinstance(data, dict) or not data.keys() <= CONFIG_KEYS:
            raise ValueError("invalid central config")
        parse_settings(data)
        encoded = json.dumps(data, ensure_ascii=False, separators=(",", ":"))
        with self.lock:
            self.vault.put(**SETTINGS_KEY, value=encoded, trusted=True)
            self.raw = dict(data)

    def overview(self):
        with self.lock:
            return {
                "configured": bool(self.raw.get("datasets")),
                "config": {k: v for k, v in self.raw.items() if k in {
                    "datasets", "sync_grants", "read_grants", "send_grants",
                    "schedule", "outbound",
                }},
            }

    async def invoke(self, uid, name, arguments):
        try:
            return await self.service.invoke(uid, name, arguments), False
        except AccessDenied:
            return {"error": "access_denied"}, True
        except ServiceError as exc:
            return exc.payload, True

    def close(self):
        self.service.stop()
        self.store.close()
