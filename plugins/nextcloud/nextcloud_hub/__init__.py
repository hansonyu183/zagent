"""Single-worker control plane. Only account tokens can bind or approve."""
import hashlib
import json
import logging
import os
import threading
import time
from pathlib import Path
from urllib.parse import urlsplit

import httpx
from fastapi import FastAPI, HTTPException, Request
from personal_bridge import personal_caller
from qwenpaw.hub.plugin_admin import PluginAdmin
from qwenpaw.hub.control_app import create_hub_app

from .dav import Dav, Stop
from .writes import decide, mutate

audit = logging.getLogger("nextcloud.audit")
audit.setLevel(logging.INFO)


def install(
    hub, socket, url, *, outer=None, transport_factory=httpx.HTTPTransport, capabilities=(), accounts=None
):
    parsed = urlsplit(url)
    if (
        parsed.scheme != "https"
        or not parsed.hostname
        or parsed.username is not None
        or parsed.query
        or parsed.fragment
    ):
        raise ValueError("需要受信 HTTPS 服务")
    url = url.rstrip("/")
    auth = hub.state.auth_service
    vault = auth.credential_vault
    app = FastAPI(
        lifespan=hub.router.lifespan_context, docs_url=None, redoc_url=None, openapi_url=None
    )
    caller = personal_caller(hub, socket, "nextcloud", "NC")
    pending: dict[str, dict] = {}
    lock = threading.Lock()

    def execute(uid, action, args):
        key = {"tenant_id": "personal-" + uid, "scope": "nextcloud", "name": "BINDING"}
        with lock:
            raw = vault.get(**key)
            binding = json.loads(raw) if raw else {}
            if action == "enrollment":
                return {"available": raw is None, "account": binding.get("account")}
            if action == "unbind":
                if raw:
                    vault.put(**key, value="{}", trusted=True)
                pending.pop(uid, None)
                return {"status": "unbound"}
            if action == "enroll":
                if raw is not None:
                    raise Stop("已有绑定历史，请由本人操作", "denied")
                target = auth.get_user(uid)
                if not target or target.disabled:
                    raise Stop("需要启用的用户", "denied")
                if accounts and args["account"] not in accounts():
                    raise Stop("请选择启用的 Nextcloud 账号", "denied")
                action = "bind"
            if action == "bind":
                binding = {"service": url, "account": args["account"], "password": args["password"]}
                with transport_factory(trust_env=False) as transport:
                    dav = Dav(transport, url, binding["account"], binding["password"])
                    if not dav.props("/")[0]:
                        raise Stop("账号无效")
                vault.put(**key, value=json.dumps(binding), trusted=True)
                pending.pop(uid, None)
            if binding.get("service") != url:
                raise Stop("请绑定 Nextcloud", "unbound")
            if action in ("show", "bind"):
                return {
                    "service": url,
                    "account": binding["account"],
                    "pending": list(pending.get(uid, {}).values()),
                }
            if action in ("approve", "reject"):
                requests = pending.get(uid, {})
                args["target"] = requests.get(args["approval"], {}).get("target", "")
                return decide(requests, action, args["approval"])
            with transport_factory(trust_env=False) as transport:
                dav = Dav(transport, url, binding["account"], binding["password"])
                if action in ("mkdir", "write", "move"):
                    return mutate(dav, action, args, pending.setdefault(uid, {}), capabilities)
                return dav.run(action, args)

    def dispatch(uid, action, args):
        try:
            result = execute(uid, action, args)
        except Stop as e:
            result = e.result
        except (KeyError, TypeError, ValueError, AttributeError, httpx.HTTPError):
            result = {"status": "failed", "reason": "请求参数、连接或服务响应无效"}
        target = str(args.get("target", args.get("path", "")))
        audit.info(
            "time=%d user=%s action=%s target=%s status=%s",
            time.time(),
            uid,
            action,
            hashlib.sha256(target.encode()).hexdigest()[:16],
            result.get("status", "success"),
        )
        return result

    def enroll(actor, uid, args):
        audit.info("enroll actor=%s", actor)
        return dispatch(uid, "enroll", args)

    def credentials(actor, uid, data):
        target = auth.get_user(uid)
        if not target or target.disabled:
            raise HTTPException(400, "需要启用的用户")
        if data is None:
            return dict(
                dispatch(uid, "enrollment", {}), username=target.username,
                service=url, accounts=accounts() if accounts else None,
            )
        if set(data) != {"account", "password"} or not all(
            isinstance(v, str) and v for v in data.values()
        ):
            raise HTTPException(400, "请填写账号和应用密码")
        result = enroll(actor, uid, data)
        if "reason" in result:
            raise HTTPException(400, result["reason"])
        return {"available": False}

    hub.state.plugin_admins.register(
        PluginAdmin("nextcloud", Path(__file__).with_name("admin.html").read_text("utf-8"), None, credentials)
    )

    @app.post("/nextcloud/manage")
    def manage(request: Request, data: dict):
        user = auth.verify_token(request.headers.get("authorization", "").removeprefix("Bearer "))
        if not user:
            raise HTTPException(403)
        action = data.pop("action", None)
        if action == "enroll":
            if not user.is_admin or not isinstance(data.get("user"), str):
                raise HTTPException(403)
            return enroll(user.user_id, data["user"], data)
        if action not in ("show", "bind", "unbind", "approve", "reject"):
            raise HTTPException(400)
        if action in ("approve", "reject"):
            data = {"approval": data.get("approval")}
        return dispatch(user.user_id, action, data)

    @app.post("/nextcloud/tool")
    def tool(request: Request, data: dict):
        uid = caller(request, data)
        if data.get("action") not in (
            "list",
            "read",
            "search",
            "write",
            "move",
            "mkdir",
        ) or not isinstance(data.get("args"), dict):
            raise HTTPException(400)
        return dispatch(uid, data["action"], data["args"])

    app.mount("/", outer or hub)
    return app


def create_app():
    return install(
        create_hub_app(),
        os.environ["NC_SOCKET"],
        os.environ["NC_URL"],
        capabilities=os.getenv("NC_CONDITIONS", "").split(),
    )
