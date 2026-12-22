"""Compose the OIT control plane and the stock single-worker QwenPaw Hub."""

import os
from pathlib import Path

from fastapi import FastAPI, HTTPException, Request
from personal_bridge import admin_page, personal_caller
from qwenpaw.hub.control_app import create_hub_app
from qwenpaw.hub.plugin_admin import PluginAdmin

from .catalog import Refused
from .control import ACTIONS, Control, audit


def create_admin(root, users):
    return management(Control(root, Path(os.environ["OIT_CONTRACTS"])), users)


def management(control, users, directory_session=None):
    def dispatch(actor, data, members):
        if data is None:
            return {"users": members, **control.overview(refresh=True)}
        result = "failed"
        try:
            response = control.manage(data, actor, members)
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
                if data.get("ledger") in control.ledgers
                else None,
                None,
                data.get("action") if data.get("action") in ACTIONS else "invalid",
                result,
            )

    def handle(actor, data):
        return dispatch(actor, data, {} if data and data.get("action") == "directory" else users())

    def credentials(actor, uid, data):
        if data is not None:
            action = data.get("action")
            if action not in ACTIONS or action == "configure":
                raise HTTPException(400, "仅支持个人授权操作")
            if action == "directory":
                if not data.get("session"):
                    if not directory_session:
                        raise HTTPException(400, "请展开管理员临时凭据，填写当前账套的 Bearer 和 CSRF")
                    selected = data.get("ledger")
                    if not isinstance(selected, str) or not selected:
                        raise HTTPException(400, "请选择账套")
                    try:
                        service, ledger, session = directory_session(selected)
                    except (OSError, ValueError):
                        raise HTTPException(503, "账套目录会话不可用") from None
                    with control.lock:
                        if control.config.get("url") != service or selected != ledger:
                            raise HTTPException(400, "请提供当前账套的管理员临时凭据")
                        return dispatch(actor, dict(data, session=session), {})
                return dispatch(actor, data, {})
            if action == "bind":
                data = dict(data, pairs=[{"user": uid, "operator": data.get("operator")}])
            else:
                data = dict(data, users=[uid])
        members = users()
        result = control.overview(refresh=True) if data is None else dispatch(actor, data, members)
        return {
            "target": uid,
            "username": members.get(uid),
            "configured": result["configured"],
            "config": {"ledgers": result["config"]["ledgers"]},
            "ledgerNames": result["ledgerNames"],
            "ledgerError": result["ledgerError"],
            "bindings": [r for r in result["bindings"] if r["user"] == uid],
        }

    return PluginAdmin(
        "oit", admin_page(__file__), handle, credentials
    )


def install(hub, socket: Path, contracts: Path, transport=None, *, runtime_transport=None, directory_session=None):
    app = FastAPI(
        lifespan=hub.router.lifespan_context, docs_url=None, redoc_url=None, openapi_url=None
    )
    control = Control(hub.state.runtime_service.root_dir, contracts, transport)
    app.state.oit_control = control
    admins = hub.state.plugin_admins
    admins.register(management(control, admins.users, directory_session))
    caller = personal_caller(hub, socket, "oit", "OIT_BRIDGE", runtime_transport)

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
