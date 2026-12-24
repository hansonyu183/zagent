"""QwenPaw 插件 wecom 入口：注册 wecom_sync / wecom_sync_status / wecom_search / wecom_get_messages / wecom_send。

可选能力（均默认关闭）：
- schedule：近实时轮询调度（#210），复用 SyncManager 全链路
- outbound：群机器人 webhook 出站（#211），含 wecom_send 工具与 auto_ack 自动应答
"""
from __future__ import annotations

import asyncio
import hashlib
import json
import logging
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
from wecom_core.outbound import ACK_TEXT, MAX_TEXT_BYTES, OutboundSender
from wecom_core.query import get_messages, search
from wecom_core.scheduler import Scheduler
from wecom_core.store import Store
from wecom_core.sync import SyncManager

logger = logging.getLogger("wecom.outbound")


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
        self.scheduler = Scheduler(
            self.sync_manager, self.settings, lambda: self.store,
            self.resolve_token, on_run=self._on_scheduled_run,
        )
        self.sender = OutboundSender(
            lambda: self.store, self.settings, self.resolve_secret,
        )

    async def on_activate(self, _ctx) -> None:
        db_path = str(context_path(self.context))
        self.store = await asyncio.to_thread(Store, db_path)
        store = self.store
        sync_manager = self.sync_manager
        scheduler = self.scheduler
        sender = self.sender
        loop = asyncio.get_running_loop()
        # 后台任务始终启动；schedule / outbound 缺省关闭时循环为空转，配置热读生效
        scheduler.start()
        sender.start()

        def shutdown() -> None:
            # 停用/替换/卸载：先停调度与出站任务，再停止接收新任务，最后安全关闭连接
            loop.call_soon_threadsafe(scheduler.stop)
            loop.call_soon_threadsafe(sender.stop)
            sync_manager.stop()
            store.close()

        self.context.resources.defer(shutdown, "wecom-shutdown")

    def settings(self):
        return parse_settings({
            k: self.context.config.get(k)
            for k in ("datasets", "sync_grants", "read_grants", "schedule", "outbound")
        })

    def resolve_secret(self, ref: str):
        """webhook 等敏感凭证只按引用读取：优先宿主 secrets，其次同名环境变量。"""
        try:
            secret = self.context.config.secret(ref)
        except Exception:
            secret = None
        if secret:
            return secret
        return os.environ.get(ref)

    async def _on_scheduled_run(self, ds, result) -> None:
        """auto_ack：调度入库新消息后，对启用应答的群合并回「收到」（按 run+群 去重）。"""
        if self.store is None or result.get("status") != "succeeded":
            return
        s = self.settings()
        if not (s.outbound.enabled and s.outbound.auto_ack):
            return
        run_id = result.get("run_id")
        if not run_id:
            return
        run = self.store.get_run(run_id, [ds.id])
        if run is None:
            return
        rows = self.store.query_records(
            "SELECT roomid, payload FROM records WHERE dataset_id=? AND updated_at>=?",
            (ds.id, run["started_at"]),
        )
        rooms = set()
        for r in rows:
            try:
                text = str(json.loads(r["payload"]).get("text", ""))
            except Exception:
                text = ""
            # 机器人自身的「收到」若被存档，不再触发应答，防自循环
            if text.strip() == ACK_TEXT:
                continue
            if s.outbound.target_for(r["roomid"]) is not None:
                rooms.add(r["roomid"])
        for roomid in sorted(rooms):
            self.store.enqueue_outbox(f"{run_id}:{roomid}", "ack", roomid, ACK_TEXT)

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
            return _json_result({
                "run": run,
                "scheduler": rt.scheduler.snapshot(s),
                "outbound": {
                    "enabled": s.outbound.enabled,
                    "auto_ack": s.outbound.auto_ack,
                    "rooms": [t.roomid for t in s.outbound.targets],
                    "outbox": rt.store.outbox_summary(),
                },
            })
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

    async def send_handler(ctx, arguments):
        """wecom_send：业务出站唯一入口（#215 报价 / #218 回执复用）。

        仅放行 outbound.targets 白名单群；审计不含正文与 webhook。
        """
        try:
            uid = caller_id(ctx.identity)
            allowed_keys = {"roomid", "text", "source_key", "kind"}
            if not isinstance(arguments, dict) or any(k not in allowed_keys for k in arguments):
                return _denied()
            roomid = arguments.get("roomid")
            text = arguments.get("text")
            kind = arguments.get("kind", "message")
            source_key = arguments.get("source_key")
            if not isinstance(roomid, str) or not roomid:
                return _denied()
            if not isinstance(text, str) or not text.strip():
                return _denied()
            if kind not in {"message", "quote", "order_receipt"}:
                return _denied()
            if source_key is not None and (not isinstance(source_key, str) or not source_key):
                return _denied()
            if len(text.encode("utf-8")) > MAX_TEXT_BYTES:
                return _json_result({
                    "status": "rejected", "error_code": "text_too_long",
                    "hint": "文本超长已拒绝，请精简后重试，不会静默截断",
                }, is_error=True)
            s = rt.settings()
            if not s.outbound.enabled or s.outbound.target_for(roomid) is None:
                return _denied()  # 未启用或未配置出站的群统一拒绝，不泄露配置
            if rt.store is None:
                return _no_store(rt)
            key = source_key or hashlib.sha256(
                f"{roomid}:{kind}:{text}".encode("utf-8")
            ).hexdigest()
            inserted = rt.store.enqueue_outbox(key, kind, roomid, text)
            # 审计：调用者、目标群、类型与字符数；不落正文、不含 webhook
            logger.info("wecom_send uid=%s roomid=%s kind=%s chars=%d queued=%s",
                        uid, roomid, kind, len(text), inserted)
            return _json_result({
                "status": "queued" if inserted else "duplicate",
                "roomid": roomid, "kind": kind,
            })
        except AccessDenied:
            return _denied()
        except Exception:
            return _internal()

    return sync_handler, status_handler, search_handler, messages_handler, send_handler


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
    ("wecom_send", "向已配置出站的企微群提交机器人文本消息（outbox 去重，异步发送）。仅业务编排使用，需管理员预先配置 outbound。",
     {
         "roomid": {"type": "string"},
         "text": {"type": "string"},
         "kind": {"type": "string", "enum": ["message", "quote", "order_receipt"]},
         "source_key": {"type": "string"},
     }, ["roomid", "text"]),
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
