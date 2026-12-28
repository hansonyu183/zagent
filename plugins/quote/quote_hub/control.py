"""受信 Hub 中心端：独占报价配置和中心 quote.db。"""
from __future__ import annotations

import json
import sys
import threading
from pathlib import Path
from types import SimpleNamespace

QUOTE_SOURCE = Path(__file__).resolve().parent.parent
QUOTE_PLUGIN = QUOTE_SOURCE / "quote"
sys.path.insert(0, str(QUOTE_PLUGIN if QUOTE_PLUGIN.is_dir() else QUOTE_SOURCE))

from main import make_handlers  # noqa: E402
from quote_core.config import parse_settings  # noqa: E402
from quote_core.store import Store  # noqa: E402

SETTINGS_KEY = {"tenant_id": "hub", "scope": "quote", "name": "CENTRAL_SETTINGS"}


class QuoteControl:
    def __init__(self, vault, db_path):
        self.vault = vault
        self.db_path = Path(db_path)
        self.db_path.parent.mkdir(parents=True, exist_ok=True)
        self.lock = threading.RLock()
        self.raw = self._read()
        self.store = Store(str(self.db_path))
        runtime = SimpleNamespace(store=self.store, settings=self.settings)
        self.handlers = dict(zip(
            ("quote_create", "quote_list", "quote_get", "quote_update",
             "quote_reject", "quote_confirm", "quote_mark_sent"),
            make_handlers(runtime),
        ))

    def _read(self):
        raw = self.vault.get(**SETTINGS_KEY)
        value = json.loads(raw) if raw else {}
        return value if isinstance(value, dict) else {}

    def settings(self):
        return parse_settings({"room_customers": self.raw.get("room_customers")})

    def configure(self, data):
        if not isinstance(data, dict) or not data.keys() <= {"room_customers"}:
            raise ValueError("invalid central config")
        parse_settings(data)
        encoded = json.dumps(data, ensure_ascii=False, separators=(",", ":"))
        with self.lock:
            self.vault.put(**SETTINGS_KEY, value=encoded, trusted=True)
            self.raw = dict(data)

    def overview(self):
        with self.lock:
            return {
                "configured": bool(self.raw.get("room_customers")),
                "config": {"room_customers": self.raw.get("room_customers", [])},
            }

    async def invoke(self, uid, name, arguments):
        if name == "quote_confirm":
            return {"error": "console_confirmation_required"}, True
        handler = self.handlers.get(name)
        if handler is None or not isinstance(arguments, dict):
            return {"error": "access_denied"}, True
        context = SimpleNamespace(identity=SimpleNamespace(user_id=uid, channel="hub"))
        try:
            result = await handler(context, arguments)
            payload = json.loads("".join(
                getattr(block, "text", "") or "" for block in result.content
            ))
            return payload, bool(result.is_error)
        except Exception:
            return {"error": "internal_error"}, True

    def console_confirm(self, actor, data):
        """仅供已认证的控制台路由调用；个人模型桥不能进入此入口。"""
        if not isinstance(data, dict) or data.keys() != {
            "draft_id", "revision", "content_hash", "confirmed",
        }:
            return {"error": "access_denied"}, True
        draft_id = data.get("draft_id")
        revision = data.get("revision")
        content_hash = data.get("content_hash")
        if (
            not isinstance(draft_id, str) or not draft_id
            or isinstance(revision, bool) or not isinstance(revision, int) or revision < 1
            or not isinstance(content_hash, str) or len(content_hash) != 64
            or data.get("confirmed") is not True
        ):
            return {"error": "access_denied"}, True
        result = self.store.confirm(actor, draft_id, revision, content_hash)
        if result is None:
            return {"error": "access_denied"}, True
        return result, bool(result.get("error"))

    def close(self):
        self.store.close()
