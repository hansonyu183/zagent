"""Test the public HTTP boundary with a synthetic Hub and real contract."""

import json
import os
import shutil
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from types import SimpleNamespace

import httpx
import pytest
from admin_api import admin_urls, publish
from qwenpaw.hub.control_app import create_hub_app
from fastapi.testclient import TestClient
from qwenpaw.hub.models import RuntimeState
from test_native import OIT, READ

from oit_hub import install


@pytest.mark.skipif(not os.getenv("OIT_SOURCE"), reason="requires oit-go contracts")
def test_concurrent_rotation_and_restart(tmp_path):
    contracts = Path(os.environ["OIT_SOURCE"]) / "contracts"
    version = json.loads((contracts / "manifest.json").read_text())["version"]
    (tmp_path / "secrets").mkdir()
    remote = OIT()
    account = SimpleNamespace(disabled=False)
    record = SimpleNamespace(
        runtime_id="ra",
        state=RuntimeState.RUNNING,
        host="127.0.0.1",
        port=1234,
    )

    enabled = True
    offline = True
    lost = False
    mismatch = False

    def runtime(request):
        assert request.url.path == "/api/plugins/oit/status"
        return httpx.Response(200, json={"enabled": enabled, "loaded": enabled})

    def network(request):
        nonlocal offline
        if offline and request.url.path.endswith("/renew"):
            offline = False
            raise httpx.ConnectError("not connected")
        if lost and request.url.path.endswith("/renew"):
            remote.active["east-one"]["grantToken"] = "sensitive-rotated"
            raise httpx.ReadTimeout("lost reply")
        if mismatch:
            return httpx.Response(409, headers={"X-OIT-Model-Version": "other"})
        if request.url.path.endswith("/_admin/organization"):
            return httpx.Response(200, json={"people": [{"operator": "one", "private": "hidden"}]})
        return remote(request)

    def start():
        hub = create_hub_app(root_dir=tmp_path)
        auth_service = hub.state.auth_service
        if not auth_service.list_users():
            auth_service.create_user(username="alice", password="test-189-pass", role="admin")
        user, token = auth_service.authenticate("alice", "test-189-pass")
        account.user_id = record.owner_user_id = user.user_id
        record.tenant_id = "personal-" + user.user_id
        hub.state.auth_service = SimpleNamespace(get_user=lambda _: account)
        service = hub.state.runtime_service = SimpleNamespace(
            root_dir=tmp_path,
            credential_provider=lambda r: {"QWENPAW_RUNTIME_INTERNAL_TOKEN": "test"},
            get=lambda _: record,
        )
        client = TestClient(
            install(
                hub,
                tmp_path / "sock",
                contracts,
                httpx.MockTransport(network),
                runtime_transport=httpx.MockTransport(runtime),
                directory_session=lambda ledger: ("https://oit.invalid", "north" if ledger == "north" else "east", auth["session"]),
            )
        )
        client.headers["Authorization"] = "Bearer " + token
        publish(tmp_path)
        key = service.credential_provider(record)["OIT_BRIDGE_TOKEN"]
        return client, {"Authorization": "Bearer " + key}

    def call(_):
        return client.post("/oit/tool", headers=headers, json=req).json()

    client, headers = start()
    req = dict(runtime="ra", tenant=record.tenant_id, name="oit_call", arguments=READ)
    auth = dict(ledger="east", session=dict(token="sensitive-admin", csrfToken="sensitive-csrf"))
    config = dict(
        action="configure",
        url="https://oit.invalid",
        client="sync",
        secret="sensitive-key",
        version=version,
        default="east",
    )
    with client:
        url, _ = admin_urls(client)
        client.post(url, json=config).raise_for_status()
        personal = url + "&user_id=" + account.user_id
        assert client.post(personal, json=config).status_code == 400
        assert client.get(personal).json()["config"]["ledgers"] == ["east", "west"]
        mismatch = True
        stale = client.get(personal).json()
        assert not stale["configured"] and stale["config"]["ledgers"] == []
        assert "模型版本" in stale["ledgerError"]
        mismatch = False
        assert not client.get(url).json()["configured"]
        client.post(url, json=config).raise_for_status()
        remote.ledgers = ["east", "north"]
        assert client.get(personal).json()["config"]["ledgers"] == ["east", "north"]
        assert client.post(personal, json=dict(action="issue", ledger="west", session=auth["session"])).status_code == 400
        directory = dict(action="directory", ledger="east")
        assert client.post(personal, json=directory).json() == {"people": [{"operator": "one"}]}
        assert client.post(personal, json=dict(directory, ledger="north")).is_success
        assert client.post(personal, json=dict(directory, ledger=[])).status_code == 400
        assert client.post(personal, json=dict(directory, ledger="west")).status_code == 400
        assert client.post(personal, json=dict(action="issue", ledger="east")).status_code == 400
        for payload in (
            dict(action="bind", **auth, operator="one", pairs=[dict(user="other", operator="two")]),
            dict(action="issue", **auth, users=["other"]),
        ):
            response = client.post(personal, json=payload).raise_for_status()
            assert [r["user"] for r in response.json()["bindings"]] == [account.user_id]
            assert "sensitive" not in response.text
        assert client.get(url + "&user_id=other").json()["bindings"] == []
        assert (
            client.post(
                "/oit/tool", headers=headers, json=dict(req, tenant="personal-b")
            ).status_code
            == 403
        )
        assert "error" in call(0)
        with ThreadPoolExecutor(4) as pool:
            assert all(r["operator"] == "one" for r in pool.map(call, range(4)))
        assert remote.renewals == 1
        mismatch = True
        assert "模型版本" in call(0)["error"]
        mismatch = False
        assert not client.get(url).json()["configured"]
        directory = dict(req, name="oit_apis", arguments={})
        assert "契约" in client.post("/oit/tool", headers=headers, json=directory).json()["error"]
        assert "契约" in call(0)["error"]
    old = headers
    client, headers = start()
    with client:
        assert not client.get(url).json()["configured"]
        assert "契约" in call(0)["error"]
        client.post(url, json=config).raise_for_status()
    source, contracts = contracts, tmp_path / "contracts"
    client, headers = start()
    with client:
        assert client.post("/oit/tool", headers=old, json=req).status_code == 403
        assert not client.get(url).json()["configured"]
        assert "契约" in call(0)["error"]
        shutil.copytree(source, contracts)
        result = client.post(url, json=config).raise_for_status().json()
        assert result["configured"] and result["bindings"][0]["operator"] == "one"
        assert call(0)["operator"] == "one"
        assert remote.renewals == 2
        enabled = False
        assert client.post("/oit/tool", headers=headers, json=req).status_code == 403
        enabled = True
        account.disabled = True
        assert client.post("/oit/tool", headers=headers, json=req).status_code == 403

    account.disabled = False
    lost = True
    client, headers = start()
    with client:
        assert "error" in call(0)
        rows = (
            client.post(url, json=dict(action="check", **auth))
            .raise_for_status()
            .json()["bindings"]
        )
        assert rows[0]["status"] == "reauthorize"
        assert "error" in call(0)
