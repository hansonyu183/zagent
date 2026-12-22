from types import SimpleNamespace
from unittest.mock import Mock

from fastapi import FastAPI
from fastapi.testclient import TestClient

import nextcloud_hub


def test_enrollment(monkeypatch, tmp_path):
    hub = FastAPI()
    hub.state.plugin_admins = Mock()
    auth = hub.state.auth_service = Mock()
    vault = auth.credential_vault
    records = {}
    vault.get.side_effect = lambda **k: records.get(k["tenant_id"])
    vault.put.side_effect = lambda **k: records.update({k["tenant_id"]: k["value"]})
    staff = SimpleNamespace(
        username="staff", user_id="u", disabled=False, is_admin=False
    )
    admin = SimpleNamespace(user_id="admin", is_admin=True)
    auth.get_user.return_value = staff
    auth.verify_token.side_effect = {"a": admin, "s": staff}.get
    monkeypatch.setattr(nextcloud_hub, "personal_caller", Mock())
    dav = Mock()
    dav.return_value.props.return_value = (True, [])
    monkeypatch.setattr(nextcloud_hub, "Dav", dav)
    client = TestClient(nextcloud_hub.install(hub, tmp_path, "https://cloud.invalid"))

    def send(token="a", account="staff", action="enroll"):
        return client.post(
            "/nextcloud/manage",
            headers={"authorization": "Bearer " + token},
            json=dict(action=action, user="u", account=account, password="test"),
        )

    assert send("s").status_code == 403
    assert send(account="other").json()["status"] == "denied"
    staff.disabled = True
    assert send().json()["status"] == "denied"
    staff.disabled = False
    page = hub.state.plugin_admins.register.call_args.args[0]
    assert page.handle is None
    assert page.credentials("admin", "u", None)["available"]
    assert page.credentials("admin", "u", {"password": "test"}) == {"available": False}
    assert page.credentials("admin", "u", None) == {
        "account": "staff", "service": "https://cloud.invalid", "available": False,
    }
    assert send().json()["status"] == "denied"
    assert send("s", action="unbind").json()["status"] == "unbound"
    assert send().json()["status"] == "denied"
    assert not page.credentials("admin", "u", None)["available"]
    assert send("s", action="bind").json()["account"] == "staff"
    assert set(records) == {"personal-u"}
