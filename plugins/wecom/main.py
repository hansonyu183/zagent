"""wecom 个人入口：独立模式直连本地服务，Hub 模式仅通过受控中心桥接。"""
from __future__ import annotations

import asyncio
import json
import os

import httpx
from qwenpaw.plugins.tools import ToolResult, ToolSpec

from wecom_core.authz import DENIED_TEXT, AccessDenied, caller_id
from wecom_core.service import ServiceError, WeComService
from wecom_core.store import Store


def _json_result(obj: dict, is_error: bool = False) -> ToolResult:
    return ToolResult.text(json.dumps(obj, ensure_ascii=False), is_error=is_error)


def _denied() -> ToolResult:
    return ToolResult.text(DENIED_TEXT, is_error=True)


def _internal() -> ToolResult:
    return _json_result({"error": "internal_error"}, is_error=True)


class _Runtime:
    def __init__(self, context):
        self.context = context
        self.store: Store | None = None
        self.service: WeComService | None = None

    async def on_activate(self, _ctx) -> None:
        db_path = str(context_path(self.context))
        self.store = await asyncio.to_thread(Store, db_path)
        self.service = WeComService(self.context.config, self.store)
        self.service.start()
        store = self.store
        service = self.service

        def shutdown() -> None:
            service.stop()
            store.close()

        self.context.resources.defer(shutdown, "wecom-shutdown")


def context_path(context):
    return context.storage.path("wecom.db")


def _no_store() -> ToolResult:
    return _json_result({"error": "plugin_not_ready"}, is_error=True)


def make_handlers(rt: _Runtime):
    def handler(name):
        async def invoke(ctx, arguments):
            try:
                if rt.service is None:
                    return _no_store()
                uid = caller_id(ctx.identity)
                return _json_result(await rt.service.invoke(uid, name, arguments))
            except AccessDenied:
                return _denied()
            except ServiceError as exc:
                return _json_result(exc.payload, is_error=True)
            except Exception:
                return _internal()
        return invoke

    return tuple(handler(name) for name, *_ in TOOL_DEFS)


def make_bridge_handler(name, *, transport=None, socket_path=None):
    """个人实例只发送临时桥接身份；可信用户身份由 Hub 从运行时记录解析。"""
    async def invoke(_ctx, arguments):
        try:
            if not isinstance(arguments, dict):
                raise ValueError("invalid arguments")
            selected = transport or httpx.AsyncHTTPTransport(
                uds=socket_path or os.environ["WECOM_BRIDGE_SOCKET"]
            )
            async with httpx.AsyncClient(
                transport=selected, timeout=120, trust_env=False,
            ) as client:
                response = await client.post(
                    "http://localhost/wecom/tool",
                    headers={"Authorization": "Bearer " + os.environ["WECOM_BRIDGE_TOKEN"]},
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
    ("wecom_sync", "按已配置授权范围触发一次企业微信增量同步，返回运行标识、状态与脱敏计数。",
     {"dataset_id": {"type": "string"}}, []),
    ("wecom_sync_status", "按运行标识查询同步进度与结果；省略时查询管理范围内最近一次运行。不会触发同步。",
     {"run_id": {"type": "string"}}, []),
    ("wecom_search", "在授权范围内按关键词、时间段、会话组合筛选已入库消息，返回摘要与续页游标。",
     {
         "keyword": {"type": "string"},
         "roomid": {"type": "string"},
         "corpid": {"type": "string"},
         "start": {"type": "integer"},
         "end": {"type": "integer"},
         "page_size": {"type": "integer", "minimum": 1, "maximum": 50},
         "cursor": {"type": "string"},
     }, []),
    ("wecom_get_messages", "读取授权会话内按时间排序的消息正文，可用同一会话内的消息标识定位上下文。",
     {
         "roomid": {"type": "string"},
         "anchor_msgid": {"type": "string"},
         "context_before": {"type": "integer", "minimum": 0, "maximum": 20},
         "context_after": {"type": "integer", "minimum": 0, "maximum": 20},
         "start": {"type": "integer"},
         "end": {"type": "integer"},
         "page_size": {"type": "integer", "minimum": 1, "maximum": 50},
         "cursor": {"type": "string"},
     }, ["roomid"]),
    ("wecom_send", "经独立发送授权向已配置群提交机器人文本消息；queued/duplicate 不代表送达，须用 wecom_send_status 核验。",
     {
         "roomid": {"type": "string"},
         "text": {"type": "string"},
         "kind": {"type": "string", "enum": ["message", "quote", "order_receipt"]},
         "source_key": {"type": "string"},
     }, ["roomid", "text"]),
    ("wecom_send_status", "按 roomid、kind、source_key 核验授权群业务消息的实际发送状态，不返回消息正文。",
     {
         "roomid": {"type": "string"},
         "kind": {"type": "string", "enum": ["message", "quote", "order_receipt"]},
         "source_key": {"type": "string"},
     }, ["roomid", "kind", "source_key"]),
]


class WeComPlugin:
    def register(self, context):
        hub_mode = bool(os.environ.get("WECOM_BRIDGE_SOCKET"))
        runtime = None if hub_mode else _Runtime(context)
        handlers = (
            tuple(make_bridge_handler(name) for name, *_ in TOOL_DEFS)
            if hub_mode else make_handlers(runtime)
        )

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


plugin = WeComPlugin()
