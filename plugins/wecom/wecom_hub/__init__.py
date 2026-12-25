"""组合受信 Hub、中心消息库和个人运行时调用桥。仅单进程部署。"""
from __future__ import annotations

import logging
import os
from contextlib import asynccontextmanager
from pathlib import Path

from fastapi import FastAPI, HTTPException, Request

from .control import WeComControl

TOOLS = {
    "wecom_sync", "wecom_sync_status", "wecom_search", "wecom_get_messages",
    "wecom_send", "wecom_send_status",
}
audit = logging.getLogger("wecom.audit")
audit.setLevel(logging.INFO)


def management(control, users):
    from fastapi import HTTPException
    from qwenpaw.hub.plugin_admin import PluginAdmin

    def handle(actor, data):
        try:
            if data is None:
                return {"users": users(), **control.overview()}
            if data.get("action") != "configure" or not isinstance(data.get("config"), dict):
                raise ValueError("invalid admin action")
            config = dict(data["config"])
            for key in ("source_token", "archive_secret", "outbound_secrets"):
                if key not in config and control.raw.get(key):
                    config[key] = control.raw[key]
            control.configure(config)
            audit.info("actor=%s action=configure result=ok", actor)
            return {"users": users(), **control.overview()}
        except (KeyError, TypeError, ValueError, AttributeError) as exc:
            audit.info("actor=%s action=configure result=denied", actor)
            raise HTTPException(400, "中心配置无效") from exc

    return PluginAdmin("wecom", Path(__file__).with_name("admin.html").read_text("utf-8"), handle)


def install(hub, socket, *, outer=None, runtime_transport=None):
    from personal_bridge import personal_caller

    root = hub.state.runtime_service.root_dir
    control = WeComControl(
        hub.state.auth_service.credential_vault,
        Path(root) / "plugin-data" / "wecom" / "wecom.db",
    )
    caller = personal_caller(hub, socket, "wecom", "WECOM_BRIDGE", runtime_transport)

    @asynccontextmanager
    async def lifespan(app):
        async with hub.router.lifespan_context(app):
            control.service.start()
            try:
                yield
            finally:
                control.close()

    app = FastAPI(lifespan=lifespan, docs_url=None, redoc_url=None, openapi_url=None)
    app.state.wecom_control = control
    admins = hub.state.plugin_admins
    admins.register(management(control, admins.users))

    @app.post("/wecom/tool")
    async def tool(request: Request, data: dict):
        uid = caller(request, data)
        name = data.get("name")
        arguments = data.get("arguments")
        if name not in TOOLS or not isinstance(arguments, dict):
            raise HTTPException(400)
        try:
            result, is_error = await control.invoke(uid, name, arguments)
        except Exception:
            # 异常文本可能含来源地址或底层库诊断，不写日志或跨桥返回。
            audit.error("user=%s tool=%s result=internal_error", uid, name)
            result, is_error = {"error": "internal_error"}, True
        return {"result": result, "is_error": is_error}

    app.mount("/", outer or hub)
    return app


def create_app():
    from qwenpaw.hub.control_app import create_hub_app

    return install(create_hub_app(), Path(os.environ["WECOM_BRIDGE_SOCKET"]))
