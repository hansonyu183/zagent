"""QwenPaw 插件 wecom 入口：注册 wecom_sync / wecom_sync_status / wecom_search / wecom_get_messages。"""
from __future__ import annotations

import asyncio
import json
import os

from qwenpaw.plugins.tools import ToolResult, ToolSpec

from wecom_core.authz import (
    DENIED_TEXT,
    AccessDenied,
    caller_id,
    check_sync_target,
    sync_dataset_ids,
)
from wecom_core.config import parse_settings
from wecom_core.query import get_messages, search
from wecom_core.store import Store
from wecom_core.sync import SyncManager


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
        self.sync_manager = SyncManager()

    async def on_activate(self, _ctx) -> None:
        db_path = str(context_path(self.context))
        self.store = await asyncio.to_thread(Store, db_path)
        store = self.store
        sync_manager = self.sync_manager

        def shutdown() -> None:
            # 停用/替换/卸载时先停止接收新任务，再安全关闭连接（在途事务已提交或回滚）
            sync_manager.stop()
            store.close()

        self.context.resources.defer(shutdown, "wecom-shutdown")

    def settings(self):
        return parse_settings({
            k: self.context.config.get(k)
            for k in ("datasets", "sync_grants", "read_grants")
        })

    def resolve_token(self, ds):
        if getattr(ds, "source_type", "http") == "sdk":
            try:
                secret = self.context.config.secret("archive_secret")
            except Exception:
                secret = None
            if secret:
                return secret
            return os.environ.get(ds.secret_env or "WECOM_ARCHIVE_SECRET")
        try:
            secret = self.context.config.secret("source_token")
        except Exception:
            secret = None
        if secret:
            return secret
        if ds.token_env:
            return os.environ.get(ds.token_env)
        return None


def context_path(context):
    return context.storage.path("wecom.db")


def _no_store(rt: _Runtime) -> ToolResult:
    return _json_result({"error": "plugin_not_ready"}, is_error=True)


def make_handlers(rt: _Runtime):
    async def sync_handler(ctx, arguments):
        try:
            uid = caller_id(ctx.identity)
            if not isinstance(arguments, dict) or any(k not in {"dataset_id"} for k in arguments):
                return _denied()
            ds_id = arguments.get("dataset_id")
            if ds_id is not None and (not isinstance(ds_id, str) or not ds_id):
                return _denied()
            s = rt.settings()
            if not s.datasets:
                return _json_result({
                    "status": "config_missing", "run_id": None,
                    "failed_stage": "config", "error_code": "datasets_not_configured",
                    "hint": "请管理员先配置 datasets 与授权范围后再触发同步",
                }, is_error=True)
            datasets = check_sync_target(uid, ds_id, s)
            if rt.store is None or rt.sync_manager.stopping:
                return _no_store(rt)
            results = await rt.sync_manager.run(datasets, rt.store, rt.resolve_token)
            if len(results) == 1:
                return _json_result(results[0])
            return _json_result({"status": "multi", "runs": results})
        except AccessDenied:
            return _denied()
        except Exception:
            return _internal()

    async def status_handler(ctx, arguments):
        try:
            uid = caller_id(ctx.identity)
            if not isinstance(arguments, dict) or any(k not in {"run_id"} for k in arguments):
                return _denied()
            run_id = arguments.get("run_id")
            if run_id is not None and (not isinstance(run_id, str) or not run_id):
                return _denied()
            s = rt.settings()
            allowed = sync_dataset_ids(uid, s)
            if not allowed:
                return _denied()
            if rt.store is None:
                return _no_store(rt)
            run = (
                rt.store.get_run(run_id, allowed)
                if run_id is not None
                else rt.store.latest_run(allowed)
            )
            if run is None and run_id is not None:
                return _denied()  # 不存在或不在管理范围返回同一拒绝
            return _json_result({"run": run})
        except AccessDenied:
            return _denied()
        except Exception:
            return _internal()

    async def search_handler(ctx, arguments):
        try:
            uid = caller_id(ctx.identity)
            s = rt.settings()
            if rt.store is None:
                return _no_store(rt)
            return _json_result(search(uid, arguments, s, rt.store))
        except AccessDenied:
            return _denied()
        except Exception:
            return _internal()

    async def messages_handler(ctx, arguments):
        try:
            uid = caller_id(ctx.identity)
            s = rt.settings()
            if rt.store is None:
                return _no_store(rt)
            return _json_result(get_messages(uid, arguments, s, rt.store))
        except AccessDenied:
            return _denied()
        except Exception:
            return _internal()

    return sync_handler, status_handler, search_handler, messages_handler


TOOL_DEFS = [
    ("wecom_sync", "按已配置授权范围触发一次企业微信增量同步，返回运行标识、状态与脱敏计数。",
     {"dataset_id": {"type": "string"}}, []),
    ("wecom_sync_status", "按运行标识查询同步进度与结果；省略时查询管理范围内最近一次运行。不会触发同步。",
     {"run_id": {"type": "string"}}, []),
    ("wecom_search", "在授权范围内按关键词、时间段、会话和发送人分类组合筛选已入库消息，返回摘要与续页游标。",
     {
         "keyword": {"type": "string"},
         "roomid": {"type": "string"},
         "corpid": {"type": "string"},
         "start": {"type": "integer"},
         "end": {"type": "integer"},
         "page_size": {"type": "integer", "minimum": 1, "maximum": 50},
         "cursor": {"type": "string"},
         "sender_group": {"type": "string", "enum": ["selected", "other", "unknown"]},
     }, []),
    ("wecom_get_messages", "读取授权会话内按时间排序的消息正文，可按发送人分类筛选并用同一会话内的消息标识定位上下文。",
     {
         "roomid": {"type": "string"},
         "anchor_msgid": {"type": "string"},
         "context_before": {"type": "integer", "minimum": 0, "maximum": 20},
         "context_after": {"type": "integer", "minimum": 0, "maximum": 20},
         "start": {"type": "integer"},
         "end": {"type": "integer"},
         "page_size": {"type": "integer", "minimum": 1, "maximum": 50},
         "cursor": {"type": "string"},
         "sender_group": {"type": "string", "enum": ["selected", "other", "unknown"]},
     }, ["roomid"]),
]


class WeComPlugin:
    def register(self, context):
        runtime = _Runtime(context)
        handlers = make_handlers(runtime)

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
