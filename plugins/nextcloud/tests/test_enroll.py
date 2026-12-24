from types import SimpleNamespace
from unittest.mock import Mock

import pytest
from fastapi import FastAPI, HTTPException
from fastapi.testclient import TestClient

import nextcloud_hub
from nextcloud_hub.dav import Stop, path


@pytest.mark.parametrize("value", ["/", "/资料 A", "/a%20b"])
def test_personal_path_preserves_names(value):
    assert path(value) == value


@pytest.mark.parametrize("value", ["a", "/a/", "/a//b", "/a/../b", "/a/.", "/a\nb", "/a\\b"])
def test_personal_path_rejects_ambiguous_names(value):
    with pytest.raises(Stop):
        path(value)


@pytest.mark.parametrize("target_admin", [False, True])
def test_enrollment(monkeypatch, tmp_path, target_admin):
    hub = FastAPI()
    hub.state.plugin_admins = Mock()
    auth = hub.state.auth_service = Mock()
    vault = auth.credential_vault
    records = {}
    vault.get.side_effect = lambda **k: records.get(k["tenant_id"])
    vault.put.side_effect = lambda **k: records.update({k["tenant_id"]: k["value"]})
    staff = SimpleNamespace(
        username="staff", user_id="u", disabled=False, is_admin=target_admin
    )
    admin = SimpleNamespace(user_id="admin", is_admin=True)
    auth.get_user.return_value = staff
    auth.verify_token.side_effect = {"a": admin, "s": staff, "other": SimpleNamespace(is_admin=False)}.get
    monkeypatch.setattr(nextcloud_hub, "personal_caller", Mock())
    dav = Mock()
    dav.return_value.props.return_value = (True, [])
    monkeypatch.setattr(nextcloud_hub, "Dav", dav)
    accounts = {"staff": "员工", "alias": "异名"}
    client = TestClient(nextcloud_hub.install(
        hub, tmp_path, "https://cloud.invalid", accounts=lambda: accounts
    ))

    def send(token="a", account="staff", action="enroll"):
        return client.post(
            "/nextcloud/manage",
            headers={"authorization": "Bearer " + token},
            json=dict(action=action, user="u", account=account, password="test"),
        )

    assert send("other").status_code == 403
    assert send(account="other").json()["status"] == "denied"
    staff.disabled = True
    assert send().json()["status"] == "denied"
    page = hub.state.plugin_admins.register.call_args.args[0]
    with pytest.raises(HTTPException) as denied:
        page.credentials("admin", "u", None)
    assert denied.value.status_code == 400
    staff.disabled = False
    assert page.handle is None
    assert page.credentials("admin", "u", None)["available"]
    assert page.credentials("admin", "u", {"account": "alias", "password": "test"}) == {"available": False}
    assert dav.call_args.args[2] == "alias"
    assert page.credentials("admin", "u", None) == {
        "account": "alias", "accounts": accounts, "username": "staff", "service": "https://cloud.invalid", "available": False,
    }
    assert send().json()["status"] == "denied"
    assert send("s", action="unbind").json()["status"] == "unbound"
    assert send().json()["status"] == "denied"
    assert not page.credentials("admin", "u", None)["available"]
    assert send("s", action="bind").json()["account"] == "staff"
    assert set(records) == {"personal-u"}
