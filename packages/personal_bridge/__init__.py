"""Issue plugin-specific runtime tokens and resolve an enabled personal caller."""
import secrets
from pathlib import Path

import httpx
from fastapi import HTTPException
from qwenpaw.hub.models import RuntimeState
from qwenpaw.utils.http import is_loopback_host


def admin_page(module):
    html = Path(module).with_name("admin.html").read_text("utf-8")
    css = Path(__file__).with_name("admin.css").read_text("utf-8")
    return html.replace("<style>", "<style>" + css, 1)


def personal_caller(hub, socket, plugin, prefix, runtime_transport=None):
    service = hub.state.runtime_service
    auth = hub.state.auth_service
    original = service.credential_provider
    keys = {}

    def provision(record):
        values = original(record)
        key = secrets.token_urlsafe(32)
        keys[record.runtime_id] = (record.tenant_id, key, values["QWENPAW_RUNTIME_INTERNAL_TOKEN"])
        return {**values, f"{prefix}_TOKEN": key, f"{prefix}_SOCKET": str(socket)}

    service.credential_provider = provision

    def caller(request, data):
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
                            path=f"/api/plugins/{plugin}/status",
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
        return user.user_id

    return caller
