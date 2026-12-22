import json
import os
import shutil
from pathlib import Path

import pytest
from fastapi.testclient import TestClient
from qwenpaw.hub.control_app import create_hub_app

from admin_api import admin_urls, publish
from oit_hub import install


@pytest.fixture
def host(tmp_path):
    hub = create_hub_app(root_dir=tmp_path)
    auth = hub.state.auth_service
    app = install(hub, tmp_path / "oit.sock", tmp_path / "contracts")
    with TestClient(app, client=("127.0.0.1", 1234)) as client:
        login = client.post(
            "/api/auth/register", json={"username": "owner", "password": "test-189-pass"}
        ).json()
        client.headers["Authorization"] = "Bearer " + login["token"]
        publish(tmp_path)
        user = auth.create_user(username="worker", password="test-189-pass")
        _, token = auth.authenticate("worker", "test-189-pass")
        yield client, user.user_id, {"Authorization": "Bearer " + token}


def test_isolation(host):
    client, uid, member = host
    url, page_url = admin_urls(client)
    assert client.get(page_url, headers=member).status_code == 403
    assert client.get(url, headers=member).status_code == 403
    assert (
        client.post(url, headers=member, json={"action": "configure"}).status_code == 403
    )
    assert uid in client.get(url).text
    assert (
        client.post(
            "/oit/tool",
            headers={"Authorization": "Bearer fake"},
            json={
                "tenant": "personal-" + uid,
                "runtime": "lab",
                "name": "oit_apis",
                "arguments": {},
            },
        ).status_code
        == 403
    )


@pytest.mark.skipif(not os.getenv("OIT_SOURCE"), reason="requires oit-go contracts")
def test_bad_contract(host, tmp_path):
    contracts = tmp_path / "contracts"
    shutil.copytree(Path(os.environ["OIT_SOURCE"]) / "contracts", contracts)
    version = json.loads((contracts / "manifest.json").read_text())["version"]
    with (contracts / "oit.openapi.json").open("ab") as f:
        f.write(b" ")
    client, _, _ = host
    url, _ = admin_urls(client)
    r = client.post(
        url,
        json=dict(
            action="configure",
            url="https://oit.invalid",
            client="sync",
            secret="synthetic",
            version=version,
            default="east",
        ),
    )
    assert r.status_code == 400
    assert "契约" in r.text and "synthetic" not in r.text


@pytest.mark.skipif(not os.getenv("OIT_SOURCE"), reason="requires oit-go contracts")
def test_console(tmp_path):
    import httpx
    from page import setup
    from test_native import OIT
    from native import Member

    contracts = Path(os.environ["OIT_SOURCE"]) / "contracts"
    version = json.loads((contracts / "manifest.json").read_text())["version"]
    hub = create_hub_app(root_dir=tmp_path)
    remote = OIT()

    def network(request):
        if request.url.path.endswith("/_admin/organization"):
            return httpx.Response(200, json={"people": [{"operator": request.headers["X-OIT-Ledger"]}]})
        return remote(request)

    app = install(
        hub, tmp_path / "oit.sock", contracts, httpx.MockTransport(network),
        directory_session=lambda ledger: (
            "https://oit.invalid", ledger, dict(token="sensitive-admin", csrfToken="sensitive-csrf")
        ),
    )
    with TestClient(app, client=("127.0.0.1", 1234)) as client:
        admin = Member(client, "owner")
        publish(tmp_path)
        setup(admin, Member(client, "alice", admin), Member(client, "bob", admin), version)


def test_deployed_extension(tmp_path, monkeypatch):
    monkeypatch.setenv("QWENPAW_HUB_PLUGIN_ADMINS", "oit_hub:create_admin")
    monkeypatch.setenv("OIT_CONTRACTS", str(tmp_path / "contracts"))
    with TestClient(create_hub_app(root_dir=tmp_path), client=("127.0.0.1", 1234)) as client:
        from native import Member

        admin = Member(client, "owner")
        client.headers.update(admin.headers)
        publish(tmp_path)
        url, page_url = admin_urls(client)
        page = client.get(page_url).raise_for_status().json()
        assert "OIT 授权管理" in page["html"]
        assert client.get(url).json()["configured"] is False
