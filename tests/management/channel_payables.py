"""ds_012 channel boundary, exclusive disposable host and empty alice volume."""

import json
import os
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.linked import sql
from tests.management.channel import build, install
from tests.runtime.first_install import prepare

REV = "ce56d94584e000f95d5ad8e362d2a841edd99f96"


def verify(stack):
    root, src = build(stack, "payables", REV)
    os.environ["OIT_SRC"] = str(src)
    host, _, govern, cmd = prepare(stack, "alice")
    subprocess.run(["go", "build", "-o", root / "oit-tools", "./cmd/oit-tools"], check=True)
    govern("template", name="reader", rules={"tool:oit": "allow"})
    govern("assign", scope="agent:alice", template="reader")
    subprocess.run(["psql", "-Xq", "-d", "ledger", "-v", "ON_ERROR_STOP=1",
                    "-f", "tests/management/testdata/payables.sql", "-f", "tests/oit/payables.sql"], env=host, check=True)
    config = json.loads((Path(host["PGHOST"]) / "config").read_text())
    config["ledgers"][0].update(reports=True, partyLedgers=True)
    (root / "config").write_text(json.dumps(config))
    channel = install(stack, src, host, govern, cmd)
    host.update(OIT_RELEASE_REPO=str(src), ZAGENT_PAYABLES_SOCKET=str(root / "pay.sock"))
    subprocess.run([root / "dispatch", "-config", root / "config"], env=host, timeout=90, check=True)
    sent = sql(channel, """SELECT message_id,conversation_id,fingerprint FROM oit_channel.first_send
        WHERE entry='business' AND attempted AND payable_filters""")
    got = sql(dict(host, PGDATABASE="inbox"), """SELECT message_id,conversation,fingerprint FROM freehand_messages
        WHERE agent='alice' AND reply='recorded' AND payable_filters""")
    assert len(sent) == 1 and sent == got
    assert not sql(dict(host, PGDATABASE="ledger"),
                   "SELECT 1 FROM isolated.mup_role_priv WHERE priv_obj_id='ebm_rep.pay'")
    print(REV, "ds_012 one execution, retry read only, reply withheld after revocation")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
