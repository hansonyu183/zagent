"""QwenPaw 插件 quote 入口（#215 报价模块）。

工具：quote_create / quote_list / quote_get / quote_update / quote_reject /
quote_confirm / quote_mark_sent。
报价文本由 Agent 在本人审价后调用 wecom_send 提交，再以 wecom_send_status=sent
核实后调用 quote_mark_sent（kind="quote"，source_key=询价消息 msgid）；本插件不直连 webhook。
"""
from __future__ import annotations

import asyncio
import json
import logging
import os
import re

import httpx
from qwenpaw.plugins.skills import SkillSpec
from qwenpaw.plugins.tools import ToolResult, ToolSpec

from quote_core.config import parse_settings
from quote_core.store import Store

logger = logging.getLogger("quote")

DENIED_TEXT = json.dumps({"error": "access_denied"}, ensure_ascii=False)
MAX_TEXT_BYTES = 1800  # 与 wecom_send 上限对齐
STATUSES = {"pending", "needs_pricing", "approved", "rejected", "sent"}


def _json_result(obj: dict, is_error: bool = False) -> ToolResult:
    return ToolResult.text(json.dumps(obj, ensure_ascii=False), is_error=is_error)


def _denied() -> ToolResult:
    return ToolResult.text(DENIED_TEXT, is_error=True)


def _internal() -> ToolResult:
    return _json_result({"error": "internal_error"}, is_error=True)


def _uid(ctx) -> str | None:
    uid = getattr(ctx.identity, "user_id", None) if ctx.identity is not None else None
    return uid if isinstance(uid, str) and uid.strip() else None


def _channel(ctx) -> str:
    return getattr(ctx.identity, "channel", "") if ctx.identity is not None else ""


def _valid_items(value) -> list[dict] | None:
    """product/unit 必填；OIT 的 spec 与 unitPriceYuan 原字符串原样保留。

    unit_price 对应 OIT unitPriceYuan；数值仍可用于人工定价，quantity/amount 仅供展示。
    """
    if not isinstance(value, list) or not 1 <= len(value) <= 20:
        return None
    items = []
    for raw in value:
        if not isinstance(raw, dict):
            return None
        allowed = {"product_id", "product", "unit", "spec", "unit_price", "quantity", "amount"}
        if any(k not in allowed for k in raw):
            return None
        product, unit = raw.get("product"), raw.get("unit")
        if not isinstance(product, str) or not product.strip():
            return None
        if not isinstance(unit, str) or not unit.strip():
            return None
        product_id = raw.get("product_id")
        if product_id is not None and (
            not isinstance(product_id, str) or not product_id.strip()
        ):
            return None
        spec = raw.get("spec")
        if spec is not None and (not isinstance(spec, str) or not spec.strip()):
            return None
        price = raw.get("unit_price")
        if isinstance(price, str):
            if not price.strip():
                return None
        elif price is not None and (
            isinstance(price, bool) or not isinstance(price, (int, float))
        ):
            return None
        quantity = raw.get("quantity")
        if quantity is not None and (isinstance(quantity, bool) or not isinstance(quantity, (int, float))):
            return None
        amount = raw.get("amount")
        if amount is not None and (isinstance(amount, bool) or not isinstance(amount, (int, float))):
            return None
        items.append({
            "product_id": product_id.strip() if isinstance(product_id, str) else None,
            "product": product.strip(), "unit": unit.strip(), "spec": spec,
            "unit_price": price, "quantity": quantity, "amount": amount,
        })
    return items


class _Runtime:
    def __init__(self, context):
        self.context = context
        self.store: Store | None = None

    async def on_activate(self, _ctx) -> None:
        db_path = str(self.context.storage.path("quote.db"))
        self.store = await asyncio.to_thread(Store, db_path)
        store = self.store
        self.context.resources.defer(store.close, "quote-shutdown")

    def settings(self):
        return parse_settings({"room_customers": self.context.config.get("room_customers")})


def make_handlers(rt: _Runtime):
    def _ready():
        return rt.store is not None

    async def create_handler(ctx, arguments):
        try:
            uid = _uid(ctx)
            if uid is None or not isinstance(arguments, dict):
                return _denied()
            allowed = {"roomid", "source_msgid", "items", "price_basis", "text", "valid_until"}
            if any(k not in allowed for k in arguments):
                return _denied()
            roomid = arguments.get("roomid")
            source_msgid = arguments.get("source_msgid")
            text = arguments.get("text")
            valid_until = arguments.get("valid_until")
            price_basis = arguments.get("price_basis", "")
            if not all(isinstance(v, str) and v.strip() for v in (roomid, source_msgid, text, valid_until)):
                return _denied()
            if not isinstance(price_basis, str):
                return _denied()
            items = _valid_items(arguments.get("items"))
            if items is None:
                return _json_result({"error": "items_invalid"}, is_error=True)
            if len(text.encode("utf-8")) > MAX_TEXT_BYTES:
                return _json_result({"error": "text_too_long",
                                     "hint": "报价文本超长，请精简，不静默截断"}, is_error=True)
            customer_id = rt.settings().customer_for_room(roomid)
            if customer_id is None:
                return _json_result({"error": "room_not_mapped",
                                     "hint": "该群未配置客户映射，转人工处理，不自动报价"}, is_error=True)
            if not _ready():
                return _json_result({"error": "plugin_not_ready"}, is_error=True)
            result = await asyncio.to_thread(
                rt.store.create, uid, roomid, customer_id, source_msgid,
                items, price_basis.strip(), text, valid_until.strip(),
            )
            logger.info("quote_create uid=%s roomid=%s status=%s", uid, roomid, result["status"])
            return _json_result(result)
        except Exception:
            return _internal()

    async def list_handler(ctx, arguments):
        try:
            uid = _uid(ctx)
            if uid is None or not isinstance(arguments, dict):
                return _denied()
            if any(k not in {"status"} for k in arguments):
                return _denied()
            status = arguments.get("status")
            if status is not None and status not in STATUSES:
                return _denied()
            if not _ready():
                return _json_result({"error": "plugin_not_ready"}, is_error=True)
            drafts = await asyncio.to_thread(rt.store.list, uid, status)
            return _json_result({"drafts": drafts})
        except Exception:
            return _internal()

    async def get_handler(ctx, arguments):
        try:
            uid = _uid(ctx)
            if uid is None or not isinstance(arguments, dict):
                return _denied()
            if any(k not in {"draft_id"} for k in arguments):
                return _denied()
            draft_id = arguments.get("draft_id")
            if not isinstance(draft_id, str) or not draft_id:
                return _denied()
            if not _ready():
                return _json_result({"error": "plugin_not_ready"}, is_error=True)
            draft = await asyncio.to_thread(rt.store.get, uid, draft_id)
            if draft is None:
                return _denied()
            return _json_result({"draft": draft})
        except Exception:
            return _internal()

    async def update_handler(ctx, arguments):
        try:
            uid = _uid(ctx)
            if uid is None or not isinstance(arguments, dict):
                return _denied()
            allowed = {"draft_id", "items", "price_basis", "text", "valid_until"}
            if any(k not in allowed for k in arguments):
                return _denied()
            draft_id = arguments.get("draft_id")
            text = arguments.get("text")
            valid_until = arguments.get("valid_until")
            price_basis = arguments.get("price_basis", "")
            if not all(isinstance(v, str) and v.strip() for v in (draft_id, text, valid_until)):
                return _denied()
            if not isinstance(price_basis, str):
                return _denied()
            items = _valid_items(arguments.get("items"))
            if items is None:
                return _json_result({"error": "items_invalid"}, is_error=True)
            if len(text.encode("utf-8")) > MAX_TEXT_BYTES:
                return _json_result({"error": "text_too_long"}, is_error=True)
            if not _ready():
                return _json_result({"error": "plugin_not_ready"}, is_error=True)
            result = await asyncio.to_thread(
                rt.store.update, uid, draft_id, text, items,
                price_basis.strip(), valid_until.strip(),
            )
            if result is None:
                return _denied()
            return _json_result(result)
        except Exception:
            return _internal()

    async def confirm_handler(ctx, arguments):
        try:
            uid = _uid(ctx)
            if uid is None or not isinstance(arguments, dict) or _channel(ctx) != "console":
                return _denied()
            allowed = {"draft_id", "revision", "content_hash", "confirmed"}
            if any(k not in allowed for k in arguments):
                return _denied()
            draft_id = arguments.get("draft_id")
            revision = arguments.get("revision")
            content_hash = arguments.get("content_hash")
            if (
                not isinstance(draft_id, str) or not draft_id
                or isinstance(revision, bool) or not isinstance(revision, int) or revision < 1
                or not isinstance(content_hash, str) or not re.fullmatch(r"[0-9a-f]{64}", content_hash)
                or arguments.get("confirmed") is not True
            ):
                return _denied()
            if not _ready():
                return _json_result({"error": "plugin_not_ready"}, is_error=True)
            result = await asyncio.to_thread(
                rt.store.confirm, uid, draft_id, revision, content_hash,
            )
            if result is None:
                return _denied()
            return _json_result(result, is_error=bool(result.get("error")))
        except Exception:
            return _internal()

    def _simple(fn, allow_error=False):
        async def handler(ctx, arguments):
            try:
                uid = _uid(ctx)
                if uid is None or not isinstance(arguments, dict):
                    return _denied()
                if any(k not in {"draft_id"} for k in arguments):
                    return _denied()
                draft_id = arguments.get("draft_id")
                if not isinstance(draft_id, str) or not draft_id:
                    return _denied()
                if not _ready():
                    return _json_result({"error": "plugin_not_ready"}, is_error=True)
                result = await asyncio.to_thread(fn, uid, draft_id)
                if result is None:
                    return _denied()
                if allow_error and result.get("error"):
                    return _json_result(result, is_error=True)
                return _json_result(result)
            except Exception:
                return _internal()
        return handler

    return (create_handler, list_handler, get_handler, update_handler,
            _simple(lambda uid, did: rt.store.reject(uid, did)),
            confirm_handler,
            _simple(lambda uid, did: rt.store.mark_sent(uid, did)))


def make_bridge_handler(name, *, transport=None, socket_path=None):
    """个人实例只发送临时桥接身份；可信用户由 Hub 从运行时记录解析。"""
    async def invoke(_ctx, arguments):
        try:
            if not isinstance(arguments, dict):
                raise ValueError("invalid arguments")
            selected = transport or httpx.AsyncHTTPTransport(
                uds=socket_path or os.environ["QUOTE_BRIDGE_SOCKET"]
            )
            async with httpx.AsyncClient(
                transport=selected, timeout=30, trust_env=False,
            ) as client:
                response = await client.post(
                    "http://localhost/quote/tool",
                    headers={"Authorization": "Bearer " + os.environ["QUOTE_BRIDGE_TOKEN"]},
                    json={
                        "tenant": os.environ["QWENPAW_TENANT_ID"],
                        "runtime": os.environ["QWENPAW_RUNTIME_ID"],
                        "name": name,
                        "arguments": arguments,
                    },
                )
                response.raise_for_status()
                envelope = response.json()
                if (
                    not isinstance(envelope, dict)
                    or not isinstance(envelope.get("result"), dict)
                    or not isinstance(envelope.get("is_error"), bool)
                    or envelope.keys() != {"result", "is_error"}
                ):
                    raise ValueError("invalid hub response")
            return ToolResult.text(
                json.dumps(envelope["result"], ensure_ascii=False),
                is_error=envelope["is_error"],
            )
        except (KeyError, OSError, httpx.HTTPError, TypeError, ValueError):
            return _json_result({"error": "hub_unavailable"}, is_error=True)

    return invoke


TOOL_DEFS = [
    ("quote_create", "为客户群询价消息创建报价草稿（需先完成 OIT 取价与主数据唯一命中）。按 (roomid, source_msgid) 去重；未配置客户映射的群拒绝。",
     {
         "roomid": {"type": "string"},
         "source_msgid": {"type": "string"},
         "items": {"type": "array", "items": {"type": "object"}},
         "price_basis": {"type": "string"},
         "text": {"type": "string"},
         "valid_until": {"type": "string"},
     }, ["roomid", "source_msgid", "items", "text", "valid_until"]),
    ("quote_list", "列出本人报价草稿摘要，可按状态筛选（pending/needs_pricing/approved/rejected/sent）。",
     {"status": {"type": "string", "enum": sorted(STATUSES)}}, []),
    ("quote_get", "读取本人报价草稿详情（明细、价格依据、报价文本、有效期、revision 与 content_hash）。",
     {"draft_id": {"type": "string"}}, ["draft_id"]),
    ("quote_update", "修改待审/待定价/已驳回草稿的明细与报价文本，修改后回到待审或待定价。",
     {
         "draft_id": {"type": "string"},
         "items": {"type": "array", "items": {"type": "object"}},
         "price_basis": {"type": "string"},
         "text": {"type": "string"},
         "valid_until": {"type": "string"},
     }, ["draft_id", "items", "text", "valid_until"]),
    ("quote_reject", "驳回待审/待定价草稿，之后可修改重新提交。",
     {"draft_id": {"type": "string"}}, ["draft_id"]),
    ("quote_confirm", "请求文员在控制台人工审价；宿主必须将本工具配置为 ask，本人批准后才会执行。确认绑定当前 revision/content_hash，修改后须重新审价。",
     {
         "draft_id": {"type": "string"},
         "revision": {"type": "integer", "minimum": 1},
         "content_hash": {"type": "string", "pattern": "^[0-9a-f]{64}$"},
         "confirmed": {"type": "boolean", "const": True},
     }, ["draft_id", "revision", "content_hash", "confirmed"]),
    ("quote_mark_sent", "仅在 wecom_send_status 返回 sent 后标记为已发送（仅 approved 状态可操作）。",
     {"draft_id": {"type": "string"}}, ["draft_id"]),
]


class QuotePlugin:
    def register(self, context):
        hub_mode = bool(os.environ.get("QUOTE_BRIDGE_SOCKET"))
        runtime = None if hub_mode else _Runtime(context)
        handlers = (
            tuple(make_bridge_handler(name) for name, *_ in TOOL_DEFS)
            if hub_mode else make_handlers(runtime)
        )
        context.register_skills(SkillSpec(directory="skills"))

        if runtime is not None:
            async def activate(ctx):
                await runtime.on_activate(ctx)

            context.on_activate(activate)
        for (name, description, props, required), handler in zip(TOOL_DEFS, handlers):
            context.register_tool(ToolSpec(
                name=name,
                description=description,
                enabled=True,
                input_schema={
                    "type": "object",
                    "properties": props,
                    "required": required,
                    "additionalProperties": False,
                },
                handler=handler,
            ))


plugin = QuotePlugin()
