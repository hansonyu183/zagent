"""组合受信 Hub、中心开单库、个人调用桥和登录本人审单页。仅单进程部署。"""
from __future__ import annotations

import logging
import os
from contextlib import asynccontextmanager
from pathlib import Path

from fastapi import FastAPI, Header, HTTPException, Request
from fastapi.responses import HTMLResponse, JSONResponse

from .control import OrderControl

TOOLS = {
    "order_create", "order_list", "order_get", "order_update", "order_reject",
    "order_confirm", "order_mark_written", "order_mark_unknown",
    "order_mark_quote_conflict",
}
STATUSES = {"pending", "needs_pricing", "approved", "rejected", "done", "unknown"}
PAGE = Path(__file__).with_name("review.html")
audit = logging.getLogger("order.audit")
audit.setLevel(logging.INFO)


def install(hub, socket, *, outer=None, runtime_transport=None):
    from personal_bridge import personal_caller

    root = hub.state.runtime_service.root_dir
    control = OrderControl(Path(root) / "plugin-data" / "order" / "order.db")
    caller = personal_caller(hub, socket, "order", "ORDER_BRIDGE", runtime_transport)

    @asynccontextmanager
    async def lifespan(app):
        async with hub.router.lifespan_context(app):
            try:
                yield
            finally:
                control.close()

    app = FastAPI(lifespan=lifespan, docs_url=None, redoc_url=None, openapi_url=None)
    app.state.order_control = control

    def require_user(authorization: str | None = Header(default=None)):
        token = authorization[7:] if authorization and authorization.startswith("Bearer ") else ""
        user = hub.state.auth_service.verify_token(token) if token else None
        if user is None:
            raise HTTPException(status_code=401, detail="Not authenticated")
        return user

    def business_response(result, is_error):
        status = 200
        if is_error:
            status = 409 if result.get("error") in {
                "confirmation_stale", "pricing_required", "oit_readback_required",
                "manual_verification_required",
            } else 403
        return JSONResponse(result, status_code=status, headers={"Cache-Control": "no-store"})

    @app.get("/order/review")
    def review_page():
        return HTMLResponse(PAGE.read_text("utf-8"), headers={"Cache-Control": "no-store"})

    @app.post("/order/tool")
    async def tool(request: Request, data: dict):
        uid = caller(request, data)
        name = data.get("name")
        arguments = data.get("arguments")
        if name not in TOOLS or not isinstance(arguments, dict):
            raise HTTPException(400)
        result, is_error = await control.invoke(uid, name, arguments)
        return {"result": result, "is_error": is_error}

    @app.get("/order/console/list")
    def console_list(status: str | None = None, authorization: str | None = Header(default=None)):
        actor = require_user(authorization)
        if status is not None and status not in STATUSES:
            raise HTTPException(400)
        drafts = control.store.list(actor.user_id, status)
        return JSONResponse({"drafts": drafts}, headers={"Cache-Control": "no-store"})

    @app.get("/order/console/get")
    def console_get(draft_id: str, authorization: str | None = Header(default=None)):
        actor = require_user(authorization)
        draft = control.store.get(actor.user_id, draft_id)
        if draft is None:
            raise HTTPException(403)
        return JSONResponse({"draft": draft}, headers={"Cache-Control": "no-store"})

    @app.post("/order/console/confirm")
    def console_confirm(data: dict, authorization: str | None = Header(default=None)):
        actor = require_user(authorization)
        result, is_error = control.console_confirm(actor.user_id, data)
        audit.info("actor=%s action=console_confirm result=%s",
                   actor.user_id, result.get("error") or result.get("status"))
        return business_response(result, is_error)

    @app.post("/order/console/mark-written")
    def console_mark_written(data: dict, authorization: str | None = Header(default=None)):
        actor = require_user(authorization)
        result, is_error = control.console_mark_written(actor.user_id, data)
        audit.info("actor=%s action=mark_written result=%s",
                   actor.user_id, result.get("error") or result.get("status"))
        return business_response(result, is_error)

    app.mount("/", outer or hub)
    return app


def create_app():
    from qwenpaw.hub.control_app import create_hub_app

    return install(create_hub_app(), Path(os.environ["ORDER_BRIDGE_SOCKET"]))
