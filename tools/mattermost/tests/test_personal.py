import asyncio
import json
import os
from pathlib import Path

import httpx
import pytest
from oit_hub import install
from oit_hub.catalog import Refused
from personal import Personal
from qwenpaw.hub.control_app import create_hub_app
from test_native import OIT, READ


def test_two_ledgers(tmp_path):
    (tmp_path / "secrets").mkdir()
    contracts = Path(os.environ["OIT_SOURCE"]) / "contracts"
    remote = OIT()
    mappings = [
        dict(ledgerId=l, operatorId=o, chatUserId="mm", state="active")
        for l, o in [("east", "one"), ("east", "other"), ("west", "two")]
    ]

    conflict = False

    def network(request):
        if request.url.path.endswith("/chat/bindings"):
            if conflict:
                binding.write_text(
                    json.dumps(dict(current, selections=[["east", "one"]]))
                )
            assert request.headers["X-OIT-Model-Version"] == control.model
            return httpx.Response(200, json={"data": {"bindings": mappings}})
        return remote(request)

    hub = create_hub_app(root_dir=tmp_path)
    app = install(hub, tmp_path / "hub.sock", contracts, httpx.MockTransport(network))
    control = app.state.oit_control
    control.configure(
        dict(
            ledgers=["east", "west"],
            url="https://oit.invalid",
            default="east",
            version=remote.manifest["version"],
            client="sync",
            secret="sensitive-key",
        )
    )
    session = dict(token="sensitive-admin", csrfToken="csrf")

    def manage(action, ledger, operator):
        control.manage(
            dict(
                action=action,
                ledger=ledger,
                session=session,
                pairs=[dict(user="hub", operator=operator)],
            ),
            "admin",
            {"hub": "tester"},
        )

    for ledger, op in [("east", "one"), ("west", "two")]:
        manage("bind", ledger, op)
        manage("issue", ledger, op)

    binding = tmp_path / "binding.json"
    current = dict(owners=[["hub", "agent", "mm"]], selections=[])
    binding.write_text(json.dumps(current))
    person = Personal("mm", "hub", "agent", control, lambda: ("east", session), binding)

    async def model(text, context, tool):
        assert text == "read"
        assert context[:2] == ("hub", "agent")
        with pytest.raises(Refused):
            tool("oit_call", dict(READ, ledger="bad"))
        assert tool("oit_apis", dict(keyword="by-number"))
        return tool("oit_call", READ)

    def run(selection):
        return asyncio.run(person.respond(model, selection + " read"))

    east, west = "oit east one", "oit west two"
    assert run(east) == dict(operator="one", ledger="east")
    assert run(west) == dict(operator="two", ledger="west")
    assert remote.renewals == 1
    for invalid in ["", "oit east", "oit east other", "oit missing two"]:
        with pytest.raises(Refused):
            run(invalid)
    mappings[0]["chatUserId"] = "another"
    with pytest.raises(Refused):
        run(east)
    mappings[0]["chatUserId"] = "mm"
    manage("revoke", "east", "one")
    with pytest.raises(Refused):
        run(east)
    assert run(west)["operator"] == "two"

    async def change_during_lookup(text, context, tool):
        nonlocal conflict
        conflict = True
        with pytest.raises(Refused):
            tool("oit_call", READ)

    calls = remote.calls.count("sup/v_ab/by-number/AB-1")
    with pytest.raises(Refused):
        asyncio.run(person.respond(change_during_lookup, west + " read"))
    assert remote.calls.count("sup/v_ab/by-number/AB-1") == calls
    conflict = False
    current["selections"] = [["west", "two"], ["east", "one"]]
    binding.write_text(json.dumps(current))
    with pytest.raises(Refused):
        run(west)
    current["selections"] = [["west", "two"]]
    current["owners"].append(["other", "agent", "mm"])
    binding.write_text(json.dumps(current))
    with pytest.raises(Refused):
        run(west)
