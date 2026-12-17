"""Install the sandbox package for a new synthetic finance user via management."""
import json
import os
import secrets
import sys

from tests.tools.acceptance import http

_, port, agent, ledger, operator = sys.argv
port = int(port)
with open(os.environ["ZAGENT_TOOL_DIRECTORY"], "x", opener=lambda path, flags: os.open(path, flags, 0o600)) as f:
    json.dump({agent: {"TokenSHA256": secrets.token_hex(32), "Keys": {"dx-excel": secrets.token_hex(32)}}}, f)
admin = http("/sessions", {"operator": "admin", "password": sys.stdin.read()}, port=port)["token"]


def govern(action, **params):
    http("/governance/" + action, params, admin, port=port)


govern("create", kind="user", id=agent, ledger=ledger, operator=operator)
govern("activate", agent=agent, enabled=True)
govern("template", name="reader", rules={"tool:oit": "allow", "tool:dx-excel": "allow",
                                         "document:workspace:finance.xlsx:create": "allow"})
govern("assign", scope="agent:" + agent, template="reader")
for action in ("register", "deploy", "grant"):
    http("/tools", dict(tool="dx-excel", action=action, version="1", mode="sandbox",
                        targets=["agent:" + agent]), admin, want=204, port=port)
