"""Exercise the session projection against the real release, without a server."""

import json
import os
from pathlib import Path

import pytest

from oit_hub.catalog import Catalog, Refused


@pytest.fixture(scope="module")
def contract():
    if not os.getenv("OIT_SOURCE"):
        pytest.skip("requires oit-go contracts")
    doc = json.loads((Path(os.environ["OIT_SOURCE"]) / "contracts/oit.openapi.json").read_bytes())
    for ops in doc["paths"].values():
        for op in ops.values():
            op.pop("x-online-permissions", None)
    return doc


def catalog(doc, routes, entries, *, mup=None, books=None, admin=False):
    return Catalog(
        doc,
        {
            "routes": routes,
            "permissions": {"administrator": admin, "mup": mup or {}},
            "availability": {"entries": entries, "books": books or {}, "allChecks": False},
        },
    )


def test_voucher(contract):
    right = {
        "read": True,
        "write": True,
        "operations": {"get": True, "create": True, "initialize": True, "calculate": True},
    }
    routes = {"voucher:BB": "eba/v_bb"}
    resources = {"eba/v_bb": right}
    c = catalog(contract, routes, resources, mup={"v_bb": "AS"})
    entries = c.search({"detail": True})["apis"]
    assert {e["path"] for e in entries} == {
        "/eba/v_bb",
        "/eba/v_bb/{id}",
        "/eba/v_bb/by-number/{number}",
        "/eba/v_bb/editor",
        "/eba/v_bb/quote",
        "/eba/v_bb/fields",
        "/eba/v_bb/references",
        "/eba/v_bb/calculate",
    }

    def post(path, **body):
        return c.resolve({"method": "POST", "path": "/eba/v_bb" + path, "body": body})

    quote = {"customerId": "C1", "productId": "P1"}
    assert post("/quote", **quote)[2]
    with pytest.raises(Refused):
        post("/quote", customerId="C1")
    values = dict(quote, spec="120", unitPriceYuan="13.015600", buckets=2)
    assert not post("", type="BB", action="create", id=None, values=values)[2]
    for invalid in ({"buckets": 0}, {"buckets": 251}, {"unitPriceYuan": 13.0156}):
        with pytest.raises(Refused):
            post("", type="BB", action="create", values={**values, **invalid})
    post("/references", type="BB", field="customerId")
    post(
        "/calculate",
        type="BB",
        action="create",
        id=None,
        phase={"event": "obj"},
        values={"header": {}, "rows": []},
    )
    with pytest.raises(Refused):
        post("/references", type="AB", field="customerId")
    with pytest.raises(Refused):
        post("/editor", type="BB", action="edit")
    with pytest.raises(Refused):
        post("/1/send")
    with pytest.raises(Refused):
        c.resolve({"method": "GET", "path": "/eba/v_bb"})
    for grants in ({}, {"write": True}, {"create": False}):
        right["operations"] = grants
        assert not catalog(contract, routes, resources, mup={"v_bb": "AS"}).entries


def test_session_route_and_master_ids(contract):
    routes = {"master:products": "res/file_res", "master:units": "res/file_res/units"}
    permissions = {
        "res/file_res": {
            "read": True,
            "write": False,
            "operations": {"get": True, "query": True, "create": True},
        }
    }
    c = catalog(contract, routes, permissions, mup={"file_res": "AB"})
    assert c.resolve({"method": "GET", "path": "/res/file_res/P-1"})[2]
    for path in ("/res/file_res/units", "/res/file_res/units/1", "/res/file_res/list/export"):
        with pytest.raises(Refused):
            c.resolve({"method": "GET", "path": path})
    assert not any(m == "POST" for m, _ in c.entries)
    assert not catalog(contract, {}, permissions).entries
    routes["master:other"] = "res/file_res"
    assert not catalog(contract, routes, permissions, mup={"file_res": "AB"}).entries


def test_master_write_identity(contract):
    right = {
        "read": True,
        "write": True,
        "operations": {"create": True, "update": True, "delete": True},
    }
    c = catalog(
        contract,
        {"master:products": "res/file_res"},
        {"res/file_res": right},
        mup={"file_res": "ASUT"},
    )
    body = {"operationId": "test", "snapshot": None, "dependencies": "", "changes": {}, "id": None}
    create = {"method": "POST", "path": "/res/file_res", "body": body}
    update = {"method": "PUT", "path": "/res/file_res/P-1", "body": dict(body, id="P-1")}
    delete = dict(update, method="DELETE", body=dict(update["body"], action="delete"))
    for request in (create, update, delete):
        assert not c.resolve(request)[2]
        with pytest.raises(Refused):
            c.resolve(dict(request, body=dict(request["body"], id="P-2")))
    for request in (dict(update, body=delete["body"]), dict(delete, body=update["body"])):
        with pytest.raises(Refused):
            c.resolve(request)


def test_ledger(contract):
    c = catalog(
        contract,
        {"cash:flows": "mio/flows"},
        {},
        mup={"flows": "A"},
        books={"flows": "A"},
    )
    args = {
        "method": "POST",
        "path": "/mio/flows/books/flows/read",
        "body": {"domain": "cash", "view": "flows", "limit": 2, "fields": {}},
    }
    assert c.resolve(args)[2]
    for change in ({"view": "initial"}, {"domain": "other"}, {"kind": "C"}):
        with pytest.raises(Refused):
            c.resolve(dict(args, body=dict(args["body"], **change)))


def test_report_and_reserved_routes(contract):
    right = {
        "read": True,
        "write": True,
        "operations": {"query": True, "get": True, "create": True},
    }
    c = catalog(
        contract,
        {"report:sample": "rep_ds/ds_ds_012", "master:invalid": "_session/grants"},
        {"rep_ds/ds_ds_012": right, "_session/grants": right},
        mup={"rep_ds_query": "E"},
    )
    assert {entry["path"].split("/")[-1] for entry in c.search({})["apis"]} == {
        "initialize",
        "candidates",
        "drill",
        "results",
        "query",
    }
    with pytest.raises(Refused):
        c.resolve({"method": "GET", "path": "/_session/grants"})


@pytest.mark.parametrize(
    "codes,admin,enabled,expected",
    [
        ("AS", False, True, True),
        ("AB", False, True, True),
        ("A", False, True, False),
        ("S", False, True, False),
        ("AU", False, True, False),
        ("AB", False, False, False),
        ("", True, True, True),
        ("", True, False, False),
    ],
)
def test_quote_uses_native_draft_admission(contract, codes, admin, enabled, expected):
    base = "eba/v_bb"
    right = {"read": True, "write": True, "operations": {"create": enabled, "calculate": True}}
    c = catalog(contract, {"voucher:BB": base}, {base: right}, mup={"v_bb": codes}, admin=admin)
    entries = c.search({"path": "/quote", "detail": True})["apis"]
    assert bool(entries) == expected
    request = {
        "method": "POST",
        "path": "/eba/v_bb/quote",
        "body": {"customerId": "C1", "productId": "P1"},
    }
    if expected:
        assert entries[0]["requestBody"] and entries[0]["responses"]
        assert c.resolve(request)[2]
    else:
        with pytest.raises(Refused):
            c.resolve(request)


def test_payable_scope(contract):
    obj = "ebm_rep.pay"
    query = {
        "method": "POST",
        "path": "/ebm/ebm_rep.pay/books/bills/read",
        "body": {"domain": "party-ledgers", "kind": "C", "view": "bills", "limit": 25},
    }
    grant = {obj: "A"}
    c = catalog(contract, {}, {}, mup=grant, books=grant)
    assert c.resolve(query)[2]
    assert len(c.search({"module": "ebm"})["apis"]) == 3
    for mup, books in (({}, grant), (grant, {})):
        with pytest.raises(Refused):
            catalog(contract, {}, {}, mup=mup, books=books).resolve(query)
    with pytest.raises(Refused):
        c.resolve(dict(query, body=dict(query["body"], kind="A")))
