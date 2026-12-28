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
    def __init__(self, vault, db_path, delivery_status=None):
        self.vault = vault
        self.db_path = Path(db_path)
        self.db_path.parent.mkdir(parents=True, exist_ok=True)
        self.lock = threading.RLock()
        # 由受信组合中心注入的只读核验函数；入参只能来自中心草稿，不接受模型自报状态。
        self.delivery_status = delivery_status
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
        if name == "quote_mark_sent":
            return self.mark_sent_verified(uid, arguments)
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

    def mark_sent_verified(self, uid, data):
        """仅中心 outbox 中匹配当前批准文本且状态为 sent 时，才允许状态落库。"""
        if not isinstance(data, dict) or set(data) != {"draft_id"}:
            return {"error": "access_denied"}, True
        draft_id = data.get("draft_id")
        if not isinstance(draft_id, str) or not draft_id:
            return {"error": "access_denied"}, True
        with self.lock:
            draft = self.store.get(uid, draft_id)
            if draft is None:
                return {"error": "access_denied"}, True
            if draft["status"] != "approved":
                return {"error": "draft_not_approved"}, True
            if (
                draft.get("confirmed_by") != uid
                or draft.get("confirmed_revision") != draft["revision"]
                or draft.get("confirmed_content_hash") != draft["content_hash"]
            ):
                return {"error": "confirmation_stale"}, True
            if self.delivery_status is None:
                return {"error": "delivery_verification_unavailable"}, True
            try:
                status = self.delivery_status(draft)
            except Exception:
                return {"error": "delivery_verification_failed"}, True
            if status != "sent":
                return {
                    "error": "delivery_not_sent",
                    "delivery_status": status if isinstance(status, str) and status else "unknown",
                }, True
            result = self.store.mark_sent(uid, draft_id)
            if result is None:
                return {"error": "draft_not_approved"}, True
            return result, False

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
