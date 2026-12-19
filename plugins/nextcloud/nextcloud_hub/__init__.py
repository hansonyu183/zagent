"""Single-worker control plane. Only account tokens can bind or approve."""
import hashlib
import json
import logging
import os
import secrets
import threading
import time
from urllib.parse import urlsplit

import httpx
from fastapi import FastAPI, HTTPException, Request
from qwenpaw.hub.control_app import create_hub_app
from qwenpaw.hub.models import RuntimeState
from qwenpaw.utils.http import is_loopback_host

from .dav import Dav, Stop
from .writes import decide, mutate

audit = logging.getLogger("nextcloud.audit")
audit.setLevel(logging.INFO)


def install(
    hub, socket, url, *, outer=None, transport_factory=httpx.HTTPTransport, capabilities=()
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
    service = hub.state.runtime_service
    auth = hub.state.auth_service
    vault = auth.credential_vault
    app = FastAPI(
        lifespan=hub.router.lifespan_context, docs_url=None, redoc_url=None, openapi_url=None
    )
    provision = service.credential_provider
    tokens = {}
    pending: dict[str, dict] = {}
    lock = threading.Lock()

    def credentials(record):
        values = provision(record)
        token = secrets.token_urlsafe(32)
        tokens[record.runtime_id] = (
            record.tenant_id,
            token,
            values["QWENPAW_RUNTIME_INTERNAL_TOKEN"],
        )
        return {**values, "NC_SOCKET": str(socket), "NC_TOKEN": token}

    service.credential_provider = credentials

    def execute(uid, action, args):
        key = {"tenant_id": "personal-" + uid, "scope": "nextcloud", "name": "BINDING"}
        with lock, transport_factory(trust_env=False) as transport:
            raw = vault.get(**key)
            binding = json.loads(raw) if raw else {}
            if action == "unbind":
                if raw:
                    vault.delete(**key)
                pending.pop(uid, None)
                return {"status": "unbound"}
            if action == "bind":
                binding = {"service": url, "account": args["account"], "password": args["password"]}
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
                return decide(pending.get(uid, {}), action, args["approval"])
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

    @app.post("/nextcloud/manage")
    def manage(request: Request, data: dict):
        user = auth.verify_token(request.headers.get("authorization", "").removeprefix("Bearer "))
        if not user:
            raise HTTPException(403)
        action = data.pop("action", None)
        if action not in ("show", "bind", "unbind", "approve", "reject"):
            raise HTTPException(400)
        return dispatch(user.user_id, action, data)

    @app.post("/nextcloud/tool")
    def tool(request: Request, data: dict):
        try:
            rid = data["runtime"]
            tenant, token, internal = tokens[rid]
            if not secrets.compare_digest(
                request.headers.get("authorization", "").encode(), ("Bearer " + token).encode()
            ):
                raise HTTPException(403)
            record = service.get(rid)
            user = auth.get_user(record.owner_user_id)
            if (
                not user
                or user.disabled
                or tenant != "personal-" + user.user_id
                or record.tenant_id != tenant
                or record.state != RuntimeState.RUNNING
                or not is_loopback_host(record.host)
            ):
                raise HTTPException(403)
            with httpx.Client(trust_env=False, timeout=3) as client:
                status = (
                    client.get(
                        httpx.URL(
                            scheme="http",
                            host=record.host,
                            port=record.port,
                            path="/api/plugins/nextcloud/status",
                        ),
                        headers={"X-QwenPaw-Runtime-Token": internal},
                    )
                    .raise_for_status()
                    .json()
                )
            if status.get("enabled") is not True or status.get("loaded") is not True:
                raise HTTPException(403)
        except (KeyError, TypeError, ValueError, AttributeError, httpx.HTTPError):
            raise HTTPException(403) from None
        if data.get("action") not in (
            "list",
            "read",
            "search",
            "write",
            "move",
            "mkdir",
        ) or not isinstance(data.get("args"), dict):
            raise HTTPException(400)
        return dispatch(user.user_id, data["action"], data["args"])

    app.mount("/", outer or hub)
    return app


def create_app():
    return install(
        create_hub_app(),
        os.environ["NC_SOCKET"],
        os.environ["NC_URL"],
        capabilities=os.getenv("NC_CONDITIONS", "").split(),
    )
