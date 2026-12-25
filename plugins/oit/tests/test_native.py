import json
import os
from concurrent.futures import ThreadPoolExecutor
from datetime import UTC, datetime, timedelta
from pathlib import Path

import httpx
import pytest
from admin_api import admin_urls
from native import native

READ = dict(method="GET", path="/sup/v_ab/by-number/AB-1")


BOOK = dict(
    method="POST",
    path="/mio/flows/books/flows/read",
    body=dict(domain="cash", view="flows", fields={}, limit=25),
)


class OIT:
    def __init__(self):
        manifest = Path(os.environ["OIT_SOURCE"]) / "contracts" / "manifest.json"
        self.manifest = json.loads(manifest.read_bytes())
        self.calls = []
        self.ledgers = ["east", "west"]
        self.targets = []
        self.active = {}
        self.renewals = 0
        self.writes = 0
        self.revoke_down = False
        self.lost_issue = False

    def grant(self, ledger, op, expired=False):
        now = datetime.now(UTC)
        gid = ledger + "-" + op
        entries = {
            "sup/v_ab": dict(
                read=True, write=True, operations={"query": True, "get": True, "send": True}
            )
        }
        books = {}
        if op != "two":
            entries["eba/v_bb"] = dict(read=True, write=True, operations={"create": True})
            books["flows"] = "A"
        grant = dict(
            token="sensitive-short-" + gid,
            csrfToken="sensitive-csrf",
            clientId="sync",
            grantId=gid,
            expiresAt=(now + timedelta(seconds=-1 if expired else 900)).isoformat(),
            grantToken="sensitive-long-" + gid + str(self.renewals),
            grantExpiresAt=(now + timedelta(days=90)).isoformat(),
            operator=dict(id=op, name=op),
            ledger=dict(id=ledger, name=ledger),
            routes={"voucher:AB": "sup/v_ab", "voucher:BB": "eba/v_bb", "cash:flows": "mio/flows"},
            permissions=dict(administrator=False, mup={"v_ab": "AU", "v_bb": "AS", "flows": "A"}),
            availability=dict(entries=entries, books=books, allChecks=False),
        )
        self.active[gid] = grant
        return grant

    def __call__(self, r):
        path = r.url.path.removeprefix("/api/v1/")
        if path == "_session/ledgers":
            assert "Authorization" not in r.headers and "X-OIT-Ledger" not in r.headers
            assert r.headers["X-OIT-Model-Version"] == self.manifest["browserModelVersion"]
            return httpx.Response(200, json={"data": [
                dict(id=k, name=k.title(), available=True) for k in self.ledgers
            ] + [dict(id="disabled", name="Disabled", available=False)]})
        ledger = r.headers["X-OIT-Ledger"]
        assert "X-OIT-Client" not in r.headers and r.url.host == "oit.invalid"
        data = json.loads(r.content) if r.content else {}
        self.calls.append(path)
        if path.startswith("_session/") and path != "_session/renew":
            assert r.headers["Authorization"] == "Bearer sensitive-admin"

        def ok(**obj):
            return httpx.Response(200, json=obj)

        if path == "_session":
            return ok(ledger=ledger, operator="manager", administrator=True, csrfVerified=True)
        if path == "_session/grants":
            return ok(
                grants=[
                    dict(
                        status="active",
                        operatorId=g["operator"]["id"],
                        clientId="sync",
                        grantId=k,
                        ledger=ledger,
                        grantExpiresAt=g["grantExpiresAt"],
                    )
                    for k, g in self.active.items()
                    if g["ledger"]["id"] == ledger
                ],
                next="",
            )
        if path == "_session/batch-issue":
            self.targets.append(data["operatorIds"])
            if self.lost_issue:
                self.grant(ledger, data["operatorIds"][0])
                raise httpx.ReadTimeout("commit unknown")
            return ok(
                results=[
                    dict(operatorId=o, code="not_found")
                    if o == "two" and len(self.targets) == 1
                    else dict(operatorId=o, grant=self.grant(ledger, o, expired=o == "one"))
                    for o in data["operatorIds"]
                ]
            )
        if path == "_session/renew":
            self.renewals += 1
            assert data["clientSecret"] == "sensitive-key"
            current = next(g for g in self.active.values() if g["grantToken"] == data["grantToken"])
            return ok(**self.grant(ledger, current["operator"]["id"]))
        if path == "_session/revoke":
            if self.revoke_down:
                return httpx.Response(503)
            for k in data["grantIds"]:
                self.active.pop(k)
            return ok(results=[dict(grantId=k, status="revoked") for k in data["grantIds"]])
        if path == "_admin/organization":
            return httpx.Response(503)
        actor = next(
            g["operator"]["id"]
            for g in self.active.values()
            if r.headers["Authorization"] == "Bearer " + g["token"] and g["ledger"]["id"] == ledger
        )
        assert r.headers["X-OIT-Model-Version"] == self.manifest["browserModelVersion"]
        if path == "eba/v_bb/quote":
            assert actor == "one" and r.method == "POST"
            assert data == {"customerId": "C1", "productId": "P1"}
            return ok(
                code=0,
                errorKey="",
                message="ok",
                requestId="q",
                data=dict(data, spec="120", unitPriceYuan="13.015600"),
            )
        if path == "eba/v_bb":
            assert actor == "one" and r.method == "POST" and data["type"] == "BB"
            if data["values"]["unitPriceYuan"] != "13.015600":
                return httpx.Response(409, json={"errorKey": "conflict"})
            return ok(
                code=0,
                errorKey="",
                message="ok",
                requestId="o",
                data={"id": "1", "voucherType": "BB"},
            )
        if path == "sup/v_ab":
            return ok(items=[])
        if path == BOOK["path"][1:]:
            assert r.method == "POST" and data == BOOK["body"] and actor == "one"
            assert r.headers["X-CSRF-Token"] == "sensitive-csrf"
            if self.calls.count(path) == 1:
                return httpx.Response(401)
            return ok(code=0, data={"items": [{"recordId": 42}]})
        if path == "sup/v_ab/1/send":
            assert r.headers["X-CSRF-Token"] == "sensitive-csrf"
            self.writes += 1
            raise httpx.ReadTimeout("sensitive-response")
        assert path == "sup/v_ab/by-number/AB-1"
        return ok(operator=actor, ledger=ledger, grantToken="sensitive-hidden")


@pytest.mark.skipif(
    not os.getenv("OIT_PACKAGE"), reason="requires packaged extension and macOS Local isolation"
)
def test_installed(caplog):
    contracts = Path(os.environ["OIT_SOURCE"]) / "contracts"
    remote = OIT()
    version = remote.manifest["version"]
    root = Path(os.environ["PLUGIN_LAB"]) / "mock"
    root.mkdir()
    with native(root, Path(os.environ["OIT_PACKAGE"]), contracts, httpx.MockTransport(remote)) as (
        admin,
        a,
        b,
        model,
    ):
        admin_url, _ = admin_urls(admin.client, admin.headers)

        def manage(action, ledger="east", **kw):
            r = admin.client.post(
                admin_url,
                json=dict(
                    action=action,
                    ledger=ledger,
                    session=dict(token="sensitive-admin", csrfToken="sensitive-csrf"),
                    **kw,
                ),
                headers=admin.headers,
            )
            assert "sensitive-" not in r.text
            if action == "directory":
                assert r.status_code == 400
                return
            r.raise_for_status()
            return r.json()["bindings"]

        def invoke(user=a, agent="default", name="oit_call", **kw):
            text = user.chat(model, name, kw, b.uid, agent)
            assert "sensitive-" not in text
            assert text.startswith("{"), text[:100]
            return json.loads(text)

        from page import setup

        denied = a.client.post("/api/hub/runtimes", headers=a.headers, json={"runtime_id": "lab-a"})
        assert denied.status_code == 403
        setup(admin, a, b, version, directory=False)
        pair = dict(user=a.uid, operator="one")

        def concurrent_read(agent):
            return invoke(a, agent, **READ)

        with ThreadPoolExecutor(2) as pool:
            assert [r["operator"] for r in pool.map(concurrent_read, ["default", "second"])] == [
                "one",
                "one",
            ]
        assert remote.calls.count("sup/v_ab/by-number/AB-1") == 2
        assert remote.renewals == 1
        manage("retry")
        assert remote.targets == [["one", "two"], ["two"]]
        manage("directory")
        assert invoke(b, **READ)["operator"] == "two"
        assert invoke(**BOOK)["data"]["items"] == [{"recordId": 42}]
        assert remote.renewals == 2
        quote = dict(
            method="POST", path="/eba/v_bb/quote", body=dict(customerId="C1", productId="P1")
        )
        price = invoke(**quote)["data"]
        assert price["unitPriceYuan"] == "13.015600"
        order = dict(
            method="POST",
            path="/eba/v_bb",
            body=dict(type="BB", action="create", values=dict(price, buckets=2)),
        )
        assert invoke(**order)["data"]["id"] == "1"
        order["body"]["values"]["unitPriceYuan"] = "12.000000"
        assert "重新报价" in invoke(**order)["error"]
        assert remote.calls.count("eba/v_bb") == 2
        assert invoke(method="GET", path="/sup/v_ab", query={"from": "20240229"})["items"] == []
        count = len(remote.calls)
        books = invoke(name="oit_apis", module="mio")["apis"]
        assert [entry["path"] for entry in books] == [BOOK["path"]]
        assert "protocol" not in books[0]
        assert invoke(b, name="oit_apis", module="mio")["apis"] == []
        assert "error" in invoke(b, **BOOK)
        assert "error" in invoke(b, method="GET", path="/sup/v_ab/sources")
        assert "error" in invoke(b, **quote)
        assert "error" in invoke(b, **order)
        entries = invoke(name="oit_apis", module="eba", detail=True)["apis"]
        assert entries[0]["requestBody"] and entries[0]["responses"]
        assert invoke(b, name="oit_apis", module="eba")["apis"] == []
        assert "unexpected" in a.chat(model, "oit_call", dict(READ, protocol="browser"), b.uid)
        for args in [
            dict(READ, path="/sup/v_ab", query={"from": "20260230"}),
            dict(READ, path="/sup/v_ab", query={"to": "20250229"}),
            dict(READ, path="/sup/v_ab/numbering/20261301"),
            dict(BOOK, body=dict(BOOK["body"], view="other")),
            dict(READ, path="/sup/v_ab/2147483648"),
            dict(READ, path="/../_session"),
            dict(READ, path="/_session/grants"),
            dict(READ, ledger="west"),
            dict(READ, path="/sup/v_ab/1/send", method="POST"),
            dict(READ, path="/sup/v_ab/by-number/%2f"),
            dict(READ, path="/mio/flows/books/flows/read", method="POST"),
        ]:
            assert "error" in invoke(**args)
        assert len(remote.calls) == count
        assert (
            "未知"
            in invoke(method="POST", path="/sup/v_ab/1/send", body={})["error"]
        )
        assert remote.writes == 1
        manage("bind", "west", pairs=[pair])
        manage("issue", "west")
        assert invoke(agent="second", ledger="west", **READ)["ledger"] == "west"
        manage("bind", pairs=[dict(user=a.uid, operator="three")])
        for agent in ("default", "second"):
            assert "error" in invoke(agent=agent, **READ)
        manage("issue", users=[a.uid])
        assert invoke(**READ)["operator"] == "three"
        remote.revoke_down = True
        rows = manage("revoke", users=[a.uid])
        assert any(r["status"] == "revoke_pending" for r in rows)
        assert "error" in invoke(**READ)
        remote.revoke_down = False
        manage("revoke", users=[a.uid])
        remote.lost_issue = True
        rows = manage("issue", users=[a.uid])
        assert any(r["status"] == "reauthorize" for r in rows)
        count = len(remote.targets)
        manage("retry")
        assert len(remote.targets) == count
        assert "error" in invoke(agent="second", **READ)
        assert invoke(b, **READ)["operator"] == "two"
        assert "sensitive-" not in caplog.text
        assert "unbound" in caplog.text and "unknown" in caplog.text
        path = "hub/admin/templates"
        base = next(t for t in admin.call(path) if t["is_default"])
        admin.call(path + "/" + base["id"], dict(base, grants={}), "PUT")
        assert a.chat(model, "oit_apis", {}, a.uid) == "unavailable"
        assert not {"oit_apis", "oit_call"} & model.tools
