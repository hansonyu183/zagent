"""受信 Hub 中心端：独占开单数据库与本人确认、核实状态。"""
from __future__ import annotations

import json
import sys
from pathlib import Path
from types import SimpleNamespace

ORDER_SOURCE = Path(__file__).resolve().parent.parent
ORDER_PLUGIN = ORDER_SOURCE / "order"
sys.path.insert(0, str(ORDER_PLUGIN if ORDER_PLUGIN.is_dir() else ORDER_SOURCE))

from main import confirmation_parts, make_handlers, written_parts  # noqa: E402
from order_core.store import Store  # noqa: E402


class OrderControl:
    def __init__(self, db_path):
        self.db_path = Path(db_path)
        self.db_path.parent.mkdir(parents=True, exist_ok=True)
        self.store = Store(str(self.db_path))
        runtime = SimpleNamespace(store=self.store)
        self.handlers = dict(zip(
            ("order_create", "order_list", "order_get", "order_update", "order_reject",
             "order_confirm", "order_mark_written", "order_mark_unknown",
             "order_mark_quote_conflict"),
            make_handlers(runtime),
        ))

    async def invoke(self, uid, name, arguments):
        if name == "order_confirm":
            return {"error": "console_confirmation_required"}, True
        if name == "order_mark_written":
            return {"error": "console_verification_required"}, True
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
        parts = confirmation_parts(data)
        if parts is None:
            return {"error": "access_denied"}, True
        result = self.store.confirm(actor, *parts)
        if result is None:
            return {"error": "access_denied"}, True
        return result, bool(result.get("error"))

    def console_mark_written(self, actor, data):
        parts = written_parts(data)
        if parts is None:
            return {"error": "access_denied"}, True
        draft_id, order_no, revision, content_hash, verification, record_id = parts
        result = self.store.mark_written(
            actor, draft_id, order_no, revision, content_hash, verification, record_id,
        )
        if result is None:
            return {"error": "access_denied"}, True
        return result, bool(result.get("error"))

    def close(self):
        self.store.close()
