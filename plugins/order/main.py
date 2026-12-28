"""QwenPaw 插件 order 入口（#218 开单模块）。

OIT 写单由 Agent 在本人确认后按文员 SOP 经 oit_call 执行；
只有 OIT 回读确证或人工核实后才能记单号，群回执经 wecom_send 且需核验送达。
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

from order_core.store import Store

logger = logging.getLogger("order")

DENIED_TEXT = json.dumps({"error": "access_denied"}, ensure_ascii=False)
STATUSES = {"pending", "needs_pricing", "approved", "rejected", "done", "unknown"}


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


def _version_fields(arguments: dict) -> bool:
    revision = arguments.get("revision")
    content_hash = arguments.get("content_hash")
    return (
        not isinstance(revision, bool) and isinstance(revision, int) and revision >= 1
        and isinstance(content_hash, str) and bool(re.fullmatch(r"[0-9a-f]{64}", content_hash))
    )


def confirmation_parts(arguments):
    if not isinstance(arguments, dict) or arguments.keys() != {
        "draft_id", "revision", "content_hash", "confirmed",
    }:
        return None
    draft_id = arguments.get("draft_id")
    if not isinstance(draft_id, str) or not draft_id or not _version_fields(arguments):
        return None
    if arguments.get("confirmed") is not True:
        return None
    return draft_id, arguments["revision"], arguments["content_hash"]


def written_parts(arguments):
    if not isinstance(arguments, dict) or arguments.keys() != {
        "draft_id", "order_no", "revision", "content_hash", "verification", "record_id",
    }:
        return None
    draft_id = arguments.get("draft_id")
    order_no = arguments.get("order_no")
    record_id = arguments.get("record_id")
    verification = arguments.get("verification")
    if (
        not all(isinstance(v, str) and v.strip() for v in (draft_id, order_no, record_id))
        or verification not in {"oit_readback", "manual_verified"}
        or not _version_fields(arguments)
    ):
        return None
    return (
        draft_id.strip(), order_no.strip(), arguments["revision"], arguments["content_hash"],
        verification, record_id.strip(),
    )


def _valid_items(value) -> list[dict] | None:
    """完整明细或单商品报价简式输入；两种形式不得混用。"""
    if not isinstance(value, list) or not 1 <= len(value) <= 50:
        return None
    items = []
    for raw in value:
        if not isinstance(raw, dict):
            return None
        allowed = {
            "product_id", "product", "unit", "spec", "quantity", "unit_price", "amount", "buckets",
        }
        if any(k not in allowed for k in raw):
            return None
        for key in ("product_id", "product"):
            if not isinstance(raw.get(key), str) or not raw[key].strip():
                return None
        buckets = raw.get("buckets")
        if buckets is not None and (
            isinstance(buckets, bool) or not isinstance(buckets, int) or not 1 <= buckets <= 250
        ):
            return None
        unit = raw.get("unit")
        if buckets is None and (not isinstance(unit, str) or not unit.strip()):
            return None
        if unit is not None and (not isinstance(unit, str) or not unit.strip()):
            return None
        spec = raw.get("spec")
        if spec is not None and (not isinstance(spec, str) or not spec.strip()):
            return None
        if buckets is not None and not isinstance(spec, str):
            return None
        quantity = raw.get("quantity")
        if quantity is not None and (
            isinstance(quantity, bool) or not isinstance(quantity, (int, float)) or quantity <= 0
        ):
            return None
        if buckets is None and quantity is None:
            return None
        price = raw.get("unit_price")
        if isinstance(price, str):
            if not price.strip():
                return None
        elif price is not None and (
            isinstance(price, bool) or not isinstance(price, (int, float))
        ):
            return None
        if buckets is not None and not isinstance(price, str):
            return None
        amount = raw.get("amount")
        if amount is not None and (isinstance(amount, bool) or not isinstance(amount, (int, float))):
            return None
        items.append({
            "product_id": raw["product_id"].strip(), "product": raw["product"].strip(),
            "unit": unit.strip() if isinstance(unit, str) else None, "spec": spec,
            "quantity": quantity, "unit_price": price, "amount": amount, "buckets": buckets,
        })
    if any(item["buckets"] is not None for item in items) and len(items) != 1:
        return None
    return items


class _Runtime:
    def __init__(self, context):
        self.context = context
        self.store: Store | None = None

    async def on_activate(self, _ctx) -> None:
        db_path = str(self.context.storage.path("order.db"))
        self.store = await asyncio.to_thread(Store, db_path)
        store = self.store
        self.context.resources.defer(store.close, "order-shutdown")


def make_handlers(rt):
    def _ready():
        return rt.store is not None

    async def create_handler(ctx, arguments):
        try:
            uid = _uid(ctx)
            if uid is None or not isinstance(arguments, dict):
                return _denied()
            allowed = {"roomid", "source_msgid", "customer_id", "items", "price_basis", "note"}
            if any(k not in allowed for k in arguments):
                return _denied()
            roomid = arguments.get("roomid")
            source_msgid = arguments.get("source_msgid")
            customer_id = arguments.get("customer_id")
            note = arguments.get("note", "")
            price_basis = arguments.get("price_basis", "")
            if not all(isinstance(v, str) and v.strip()
                       for v in (roomid, source_msgid, customer_id)):
                return _denied()
            if not isinstance(note, str) or not isinstance(price_basis, str):
                return _denied()
            items = _valid_items(arguments.get("items"))
            if items is None:
                return _json_result({
                    "error": "items_invalid",
                    "hint": "完整明细需 OIT product_id、商品名、单位与正数数量；单商品报价简式需 spec、原始价格字符串和 1–250 整数桶数",
                }, is_error=True)
            if not _ready():
                return _json_result({"error": "plugin_not_ready"}, is_error=True)
            result = await asyncio.to_thread(
                rt.store.create, uid, roomid, source_msgid, customer_id,
                items, price_basis.strip(), note.strip(),
            )
            logger.info("order_create uid=%s roomid=%s status=%s", uid, roomid, result["status"])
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
            allowed = {"draft_id", "customer_id", "items", "price_basis", "note"}
            if any(k not in allowed for k in arguments):
                return _denied()
            draft_id = arguments.get("draft_id")
            customer_id = arguments.get("customer_id")
            note = arguments.get("note", "")
            price_basis = arguments.get("price_basis", "")
            if not all(isinstance(v, str) and v.strip() for v in (draft_id, customer_id)):
                return _denied()
            if not isinstance(note, str) or not isinstance(price_basis, str):
                return _denied()
            items = _valid_items(arguments.get("items"))
            if items is None:
                return _json_result({"error": "items_invalid"}, is_error=True)
            if not _ready():
                return _json_result({"error": "plugin_not_ready"}, is_error=True)
            result = await asyncio.to_thread(
                rt.store.update, uid, draft_id, customer_id, items,
                price_basis.strip(), note.strip(),
            )
            if result is None:
                return _denied()
            return _json_result(result)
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

    async def confirm_handler(ctx, arguments):
        try:
            uid = _uid(ctx)
            if uid is None or _channel(ctx) != "console":
                return _denied()
            parts = confirmation_parts(arguments)
            if parts is None or not _ready():
                return _denied()
            result = await asyncio.to_thread(rt.store.confirm, uid, *parts)
            if result is None:
                return _denied()
            return _json_result(result, is_error=bool(result.get("error")))
        except Exception:
            return _internal()

    async def mark_written_handler(ctx, arguments):
        try:
            uid = _uid(ctx)
            if uid is None or _channel(ctx) != "console":
                return _denied()
            parts = written_parts(arguments)
            if parts is None or not _ready():
                return _denied()
            draft_id, order_no, revision, content_hash, verification, record_id = parts
            result = await asyncio.to_thread(
                rt.store.mark_written, uid, draft_id, order_no, revision,
                content_hash, verification, record_id,
            )
            if result is None:
                return _denied()
            logger.info("order_written uid=%s draft=%s verification=%s",
                        uid, draft_id, result.get("verification"))
            return _json_result(result, is_error=bool(result.get("error")))
        except Exception:
            return _internal()

    return (create_handler, list_handler, get_handler, update_handler,
            _simple(lambda uid, did: rt.store.reject(uid, did)),
            confirm_handler,
            mark_written_handler,
            _simple(lambda uid, did: rt.store.mark_unknown(uid, did)),
            _simple(lambda uid, did: rt.store.mark_quote_conflict(uid, did)))


def make_bridge_handler(name, *, transport=None, socket_path=None):
    """个人实例只发送运行时凭据与参数；可信用户由 Hub 从运行时记录解析。"""
    async def invoke(_ctx, arguments):
        try:
            if not isinstance(arguments, dict):
                raise ValueError("invalid arguments")
            selected = transport or httpx.AsyncHTTPTransport(
                uds=socket_path or os.environ["ORDER_BRIDGE_SOCKET"]
            )
            async with httpx.AsyncClient(
                transport=selected, timeout=30, trust_env=False,
            ) as client:
                response = await client.post(
                    "http://localhost/order/tool",
                    headers={"Authorization": "Bearer " + os.environ["ORDER_BRIDGE_TOKEN"]},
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
                    or envelope.keys() != {"result", "is_error"}
                    or not isinstance(envelope.get("result"), dict)
                    or not isinstance(envelope.get("is_error"), bool)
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
    ("order_create", "为销售报单消息创建开单草稿。支持完整明细，或单商品 spec + unitPriceYuan 原字符串 + 1–250 整数 buckets 的报价简式；中心库按 (roomid, source_msgid) 去重。",
     {
         "roomid": {"type": "string"}, "source_msgid": {"type": "string"},
         "customer_id": {"type": "string"}, "items": {"type": "array", "items": {"type": "object"}},
         "price_basis": {"type": "string"}, "note": {"type": "string"},
     }, ["roomid", "source_msgid", "customer_id", "items"]),
    ("order_list", "列出本人开单草稿摘要，可按状态筛选（pending/needs_pricing/approved/rejected/done/unknown）。",
     {"status": {"type": "string", "enum": sorted(STATUSES)}}, []),
    ("order_get", "读取本人开单草稿详情（客户、明细、价格依据、版本、确认与核实记录）。",
     {"draft_id": {"type": "string"}}, ["draft_id"]),
    ("order_update", "修改待确认/待定价/已驳回草稿，修改后版本递增且旧确认失效。",
     {
         "draft_id": {"type": "string"}, "customer_id": {"type": "string"},
         "items": {"type": "array", "items": {"type": "object"}},
         "price_basis": {"type": "string"}, "note": {"type": "string"},
     }, ["draft_id", "customer_id", "items"]),
    ("order_reject", "驳回待确认/待定价草稿，之后可修改重新提交。",
     {"draft_id": {"type": "string"}}, ["draft_id"]),
    ("order_confirm", "请求文员在控制台确认当前 revision/content_hash；宿主必须配置 ask，本人批准后执行。待定价禁止确认。",
     {
         "draft_id": {"type": "string"}, "revision": {"type": "integer", "minimum": 1},
         "content_hash": {"type": "string", "pattern": "^[0-9a-f]{64}$"},
         "confirmed": {"type": "boolean", "const": True},
     }, ["draft_id", "revision", "content_hash", "confirmed"]),
    ("order_mark_written", "OIT 回读确证后记录单号（approved），或 unknown 经人工核实后补录；须绑定当前版本、携带核实方式与记录标识，宿主配置 ask。",
     {
         "draft_id": {"type": "string"}, "order_no": {"type": "string"},
         "revision": {"type": "integer", "minimum": 1},
         "content_hash": {"type": "string", "pattern": "^[0-9a-f]{64}$"},
         "verification": {"type": "string", "enum": ["oit_readback", "manual_verified"]},
         "record_id": {"type": "string"},
     }, ["draft_id", "order_no", "revision", "content_hash", "verification", "record_id"]),
    ("order_mark_unknown", "OIT 写入结果不明时标记待核实（仅 approved 可操作）；禁止自动重放，人工核实后才可补录。",
     {"draft_id": {"type": "string"}}, ["draft_id"]),
    ("order_mark_quote_conflict", "OIT 返回价格或规格冲突时作废旧确认并转为待定价；必须重新询价、更新草稿并再次本人确认。",
     {"draft_id": {"type": "string"}}, ["draft_id"]),
]


class OrderPlugin:
    def register(self, context):
        hub_mode = bool(os.environ.get("ORDER_BRIDGE_SOCKET"))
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
                name=name, description=description, enabled=True,
                input_schema={"type": "object", "properties": props,
                              "required": required, "additionalProperties": False},
                handler=handler,
            ))


plugin = OrderPlugin()
