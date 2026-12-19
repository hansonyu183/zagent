"""Compose the OIT control plane and the stock single-worker QwenPaw Hub."""

import os
from pathlib import Path

from fastapi import FastAPI, HTTPException, Request
from fastapi.responses import FileResponse
from personal_bridge import personal_caller
from qwenpaw.hub.control_app import create_hub_app

from .catalog import Refused
from .control import ACTIONS, Control, audit


def install(hub, socket: Path, contracts: Path, transport=None, *, runtime_transport=None):
    app = FastAPI(
        lifespan=hub.router.lifespan_context, docs_url=None, redoc_url=None, openapi_url=None
    )
    service = hub.state.runtime_service
    auth = hub.state.auth_service
    control = Control(service.root_dir, contracts, transport)

    def users():
        return {u.user_id: u.username for u in auth.list_users() if not u.disabled}

    @app.get("/oit")
    def page():
        return FileResponse(
            Path(__file__).with_name("admin.html"), headers={"Cache-Control": "no-store"}
        )

    caller = personal_caller(hub, socket, "oit", "OIT_BRIDGE", runtime_transport)

    def admin(request: Request):
        user = auth.verify_token(request.headers.get("authorization", "").removeprefix("Bearer "))
        if not user or not user.is_admin:
            raise HTTPException(403)
        return user

    @app.get("/oit/admin")
    def overview(request: Request):
        admin(request)
        return {"users": users(), **control.overview()}

    @app.post("/oit/admin")
    def manage(request: Request, data: dict):
        actor = admin(request).user_id
        result = "failed"
        try:
            response = control.manage(data, actor, users())
            result = "ok"
            return response
        except Refused as exc:
            raise HTTPException(400, str(exc)) from None
        except (KeyError, TypeError, ValueError, AttributeError):
            raise HTTPException(400, "管理参数或服务响应无效") from None
        finally:
            audit(
                actor,
                data.get("ledger")
                if data.get("ledger") in control.config.get("ledgers", [])
                else None,
                None,
                data.get("action") if data.get("action") in ACTIONS else "invalid",
                result,
            )

    @app.post("/oit/tool")
    def tool(request: Request, data: dict):
        uid = caller(request, data)
        try:
            if data.get("name") not in ("oit_call", "oit_apis") or not isinstance(
                data.get("arguments"), dict
            ):
                raise HTTPException(400)
            return control.tool(uid, data["name"], data["arguments"])
        except Refused as exc:
            return {"error": str(exc)}
        except (KeyError, TypeError, ValueError, AttributeError):
            return {"error": "请求参数或服务响应无效"}

    app.mount("/", hub)
    return app


def create_app():
    return install(
        create_hub_app(), Path(os.environ["OIT_BRIDGE_SOCKET"]), Path(os.environ["OIT_CONTRACTS"])
    )
