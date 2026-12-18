import json
import os
import shutil
from pathlib import Path

import pytest
from fastapi.testclient import TestClient
from qwenpaw.hub.control_app import create_hub_app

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
        user = auth.create_user(username="worker", password="test-189-pass")
        _, token = auth.authenticate("worker", "test-189-pass")
        yield client, user.user_id, {"Authorization": "Bearer " + token}


def test_isolation(host):
    client, uid, member = host
    assert client.get("/oit/admin", headers=member).status_code == 403
    assert (
        client.post("/oit/admin", headers=member, json={"action": "configure"}).status_code == 403
    )
    assert uid in client.get("/oit/admin").text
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
    with (contracts / "browser.openapi.json").open("ab") as f:
        f.write(b" ")
    client, _, _ = host
    r = client.post(
        "/oit/admin",
        json=dict(
            action="configure",
            url="https://oit.invalid",
            client="sync",
            secret="synthetic",
            version=version,
            ledgers=["east"],
            default="east",
        ),
    )
    assert r.status_code == 400
    assert "契约" in r.text and "synthetic" not in r.text
