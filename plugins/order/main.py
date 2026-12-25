"""QwenPaw 插件 order 入口（#218 开单模块）。

工具：order_create / order_list / order_get / order_update / order_reject /
order_confirm / order_mark_written / order_mark_unknown / order_mark_quote_conflict。
OIT 写单由 Agent 在 order_confirm 后按文员 SOP 经 oit_call 执行；
群回执经 wecom 插件 wecom_send（kind="order_receipt"，source_key=报单消息 msgid）。
本插件不直连 OIT、不直连 webhook。
"""
from __future__ import annotations

import asyncio
import json
import logging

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


def _valid_items(value) -> list[dict] | None:
    """完整明细或单商品报价简式输入；两种形式不得混用。

    完整明细要求 product_id / product / unit / 正数 quantity。报价简式仅允许一个商品，
    要求 spec、unitPriceYuan 原字符串和 1–250 的整数 buckets；quantity 不能代替 buckets。
    """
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


def make_handlers(rt: _Runtime):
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

    async def mark_written_handler(ctx, arguments):
        try:
            uid = _uid(ctx)
            if uid is None or not isinstance(arguments, dict):
                return _denied()
            if any(k not in {"draft_id", "order_no"} for k in arguments):
                return _denied()
            draft_id = arguments.get("draft_id")
            order_no = arguments.get("order_no")
            if not all(isinstance(v, str) and v.strip() for v in (draft_id, order_no)):
                return _denied()
            if not _ready():
                return _json_result({"error": "plugin_not_ready"}, is_error=True)
            result = await asyncio.to_thread(rt.store.mark_written, uid, draft_id, order_no.strip())
            if result is None:
                return _denied()
            logger.info("order_written uid=%s draft=%s", uid, draft_id)
            return _json_result(result)
        except Exception:
            return _internal()

    return (create_handler, list_handler, get_handler, update_handler,
            _simple(lambda uid, did: rt.store.reject(uid, did)),
            _simple(lambda uid, did: rt.store.confirm(uid, did), allow_error=True),
            mark_written_handler,
            _simple(lambda uid, did: rt.store.mark_unknown(uid, did)),
            _simple(lambda uid, did: rt.store.mark_quote_conflict(uid, did)))


TOOL_DEFS = [
    ("order_create", "为销售报单消息创建开单草稿。支持完整明细，或单商品 spec + unitPriceYuan 原字符串 + 1–250 整数 buckets 的报价简式；按 (roomid, source_msgid) 去重。",
     {
         "roomid": {"type": "string"},
         "source_msgid": {"type": "string"},
         "customer_id": {"type": "string"},
         "items": {"type": "array", "items": {"type": "object"}},
         "price_basis": {"type": "string"},
         "note": {"type": "string"},
     }, ["roomid", "source_msgid", "customer_id", "items"]),
    ("order_list", "列出本人开单草稿摘要，可按状态筛选（pending/needs_pricing/approved/rejected/done/unknown）。",
     {"status": {"type": "string", "enum": sorted(STATUSES)}}, []),
    ("order_get", "读取本人开单草稿详情（客户、明细、价格依据、单号、状态）。",
     {"draft_id": {"type": "string"}}, ["draft_id"]),
    ("order_update", "修改待确认/待定价/已驳回草稿，改后回到待确认或待定价。",
     {
         "draft_id": {"type": "string"},
         "customer_id": {"type": "string"},
         "items": {"type": "array", "items": {"type": "object"}},
         "price_basis": {"type": "string"},
         "note": {"type": "string"},
     }, ["draft_id", "customer_id", "items"]),
    ("order_reject", "驳回待确认/待定价草稿，之后可修改重新提交。",
     {"draft_id": {"type": "string"}}, ["draft_id"]),
    ("order_confirm", "文员确认开单。待人工定价草稿禁止确认。返回写单载荷；报价简式返回未经舍入的 oit_values，随后按文员 SOP 经 oit_call 写 OIT 销售订单。",
     {"draft_id": {"type": "string"}}, ["draft_id"]),
    ("order_mark_written", "写单成功或结果不明经人工核实后，补录 OIT 单号并标记已开单（approved/unknown 可操作）。",
     {"draft_id": {"type": "string"}, "order_no": {"type": "string"}}, ["draft_id", "order_no"]),
    ("order_mark_unknown", "OIT 写入结果不明时标记待核实（仅 approved 可操作）；禁止自动重放，人工核实后 order_mark_written 补录。",
     {"draft_id": {"type": "string"}}, ["draft_id"]),
    ("order_mark_quote_conflict", "OIT 返回价格或规格冲突时作废旧确认并转为待定价；必须重新询价、更新草稿并再次人工确认，禁止重放旧写单载荷。",
     {"draft_id": {"type": "string"}}, ["draft_id"]),
]


class OrderPlugin:
    def register(self, context):
        runtime = _Runtime(context)
        handlers = make_handlers(runtime)
        context.register_skills(SkillSpec(directory="skills"))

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


plugin = OrderPlugin()
