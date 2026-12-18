"""Compose the OIT control plane and the stock single-worker QwenPaw Hub."""

import os
import secrets
from pathlib import Path

import httpx
from fastapi import FastAPI, HTTPException, Request
from fastapi.responses import FileResponse
from qwenpaw.hub.control_app import create_hub_app
from qwenpaw.hub.models import RuntimeState
from qwenpaw.utils.http import is_loopback_host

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

    original = service.credential_provider
    keys = {}

    def provision(record):
        values = original(record)
        key = secrets.token_urlsafe(32)
        keys[record.runtime_id] = (record.tenant_id, key, values["QWENPAW_RUNTIME_INTERNAL_TOKEN"])
        return {**values, "OIT_BRIDGE_TOKEN": key, "OIT_BRIDGE_SOCKET": str(socket)}

    service.credential_provider = provision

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
        rid = data.get("runtime")
        if not isinstance(rid, str) or rid not in keys:
            raise HTTPException(403)
        tenant, key, internal = keys[rid]
        if not secrets.compare_digest(
            request.headers.get("authorization", "").encode(), ("Bearer " + key).encode()
        ):
            raise HTTPException(403)
        try:
            record = service.get(rid)
        except KeyError:
            raise HTTPException(403) from None
        user = auth.get_user(record.owner_user_id)
        if (
            record.state != RuntimeState.RUNNING
            or not is_loopback_host(record.host)
            or not user
            or user.disabled
            or tenant != "personal-" + user.user_id
            or record.tenant_id != tenant
            or data.get("tenant") != tenant
        ):
            raise HTTPException(403)
        try:
            with httpx.Client(transport=runtime_transport, trust_env=False, timeout=3) as client:
                status = (
                    client.get(
                        httpx.URL(
                            scheme="http",
                            host=record.host,
                            port=record.port,
                            path="/api/plugins/oit/status",
                        ),
                        headers={"X-QwenPaw-Runtime-Token": internal},
                    )
                    .raise_for_status()
                    .json()
                )
            if status.get("enabled") is not True or status.get("loaded") is not True:
                raise HTTPException(403)
        except (httpx.HTTPError, ValueError, AttributeError):
            raise HTTPException(403) from None
        try:
            if data.get("name") not in ("oit_call", "oit_apis") or not isinstance(
                data.get("arguments"), dict
            ):
                raise HTTPException(400)
            return control.tool(user.user_id, data["name"], data["arguments"])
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
