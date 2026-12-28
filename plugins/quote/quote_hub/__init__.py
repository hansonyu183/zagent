"""组合受信 Hub、中心报价库、个人调用桥和控制台审价入口。仅单进程部署。"""
from __future__ import annotations

import logging
import os
from contextlib import asynccontextmanager
from pathlib import Path

from fastapi import FastAPI, Header, HTTPException, Request
from fastapi.responses import JSONResponse

from .control import QuoteControl

TOOLS = {
    "quote_create", "quote_list", "quote_get", "quote_update",
    "quote_reject", "quote_confirm", "quote_mark_sent",
}
audit = logging.getLogger("quote.audit")
audit.setLevel(logging.INFO)


def management(control, users):
    from qwenpaw.hub.plugin_admin import PluginAdmin

    def handle(actor, data):
        try:
            if data is None:
                return {"users": users(), **control.overview()}
            if data.get("action") != "configure" or not isinstance(data.get("config"), dict):
                raise ValueError("invalid admin action")
            control.configure(dict(data["config"]))
            audit.info("actor=%s action=configure result=ok", actor)
            return {"users": users(), **control.overview()}
        except (KeyError, TypeError, ValueError, AttributeError) as exc:
            audit.info("actor=%s action=configure result=denied", actor)
            raise HTTPException(400, "中心配置无效") from exc

    return PluginAdmin("quote", Path(__file__).with_name("admin.html").read_text("utf-8"), handle)


def install(hub, socket, *, outer=None, runtime_transport=None, delivery_status=None):
    from personal_bridge import personal_caller

    root = hub.state.runtime_service.root_dir
    control = QuoteControl(
        hub.state.auth_service.credential_vault,
        Path(root) / "plugin-data" / "quote" / "quote.db",
        delivery_status=delivery_status,
    )
    caller = personal_caller(hub, socket, "quote", "QUOTE_BRIDGE", runtime_transport)

    @asynccontextmanager
    async def lifespan(app):
        async with hub.router.lifespan_context(app):
            try:
                yield
            finally:
                control.close()

    app = FastAPI(lifespan=lifespan, docs_url=None, redoc_url=None, openapi_url=None)
    app.state.quote_control = control
    admins = hub.state.plugin_admins
    admins.register(management(control, admins.users))

    def require_user(authorization: str | None = Header(default=None)):
        token = authorization[7:] if authorization and authorization.startswith("Bearer ") else ""
        user = hub.state.auth_service.verify_token(token) if token else None
        if user is None:
            raise HTTPException(status_code=401, detail="Not authenticated")
        return user

    @app.post("/quote/tool")
    async def tool(request: Request, data: dict):
        uid = caller(request, data)
        name = data.get("name")
        arguments = data.get("arguments")
        if name not in TOOLS or not isinstance(arguments, dict):
            raise HTTPException(400)
        result, is_error = await control.invoke(uid, name, arguments)
        return {"result": result, "is_error": is_error}

    @app.post("/quote/console/confirm")
    def console_confirm(data: dict, authorization: str | None = Header(default=None)):
        # 独立已认证 HTTP 动作，不接受个人运行时桥或模型自报身份。
        actor = require_user(authorization)
        result, is_error = control.console_confirm(actor.user_id, data)
        status = 200
        if is_error:
            status = 409 if result.get("error") in {"confirmation_stale", "pricing_required"} else 403
        audit.info(
            "actor=%s action=console_confirm result=%s",
            actor.user_id, result.get("error") or result.get("status"),
        )
        return JSONResponse(result, status_code=status, headers={"Cache-Control": "no-store"})

    app.mount("/", outer or hub)
    return app


def create_app():
    from qwenpaw.hub.control_app import create_hub_app

    return install(create_hub_app(), Path(os.environ["QUOTE_BRIDGE_SOCKET"]))
