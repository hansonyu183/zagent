"""AB-only fixture in a disposable integration tree. See docs/oit-entry.md."""

import argparse
import json
import os
import secrets
import socket
import subprocess
import time
from contextlib import ExitStack
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from tests.freehand.linked import sql, start
from tests.freehand.quota import governance, management
from tests.management.channel import REV, build, install
from tests.tools.acceptance import docker

SELECTION_REV = "8d8cb06a8a677a3dfe3c07b5178816d651c9881c"


def verify(stack, selection):
    assert not docker("ps", "-aq")
    root, src = build(stack, "ab", SELECTION_REV if selection else REV)
    settings = {k: os.environ[k] for k in ("ZAGENT_SOCKET", "ZAGENT_IMAGE")}
    settings["ZAGENT_FREEHAND_GATEWAY"] = "https://gateway.test/v1"
    port = stack.enter_context(socket.socket())
    port.bind(("127.0.0.1", 0))
    address = port.getsockname()
    oit = f"http://127.0.0.1:{address[1]}"
    home, env = management(stack, OIT_URL=oit, **settings)
    host = {**settings, **{k: env[k] for k in ("PATH", "PGUSER", "PGDATABASE", "PGHOST")}}
    for name, files in (("ledger", ["tests/oit/identity.sql", "tests/management/directory.sql"]),
                        ("grants", [src / "internal/agentgrant/schema.sql"])):
        subprocess.run(["createdb", name], env=host, check=True)
        for path in files:
            subprocess.run(["psql", "-Xq", "-d", name, "-v", "ON_ERROR_STOP=1", "-v", "amount=22.50",
                            "-f", path], env=host, check=True)
    subprocess.run(["go", "build", "-o", root / "oit", "./cmd/oit"], cwd=src, check=True)
    subprocess.run(["go", "build", "-o", str(root) + "/", "./cmd/oit-tools", "./cmd/zagent-first-install"], check=True)
    config = home / "config"
    config.write_text(json.dumps({"listen": oit.removeprefix("http://"), "ledgers": [
        dict(id="trial", driver="postgres", schema="isolated", dsn="dbname=ledger")]}))
    caller, seal = secrets.token_hex(32), secrets.token_bytes(32)
    (root / "caller").write_text(caller)
    (root / "seal").write_bytes(seal)
    port.close()
    upstream = start(stack, dict(host, OIT_AGENT_DSN="dbname=grants", OIT_AGENT_KEY=caller),
                     root / "oit", "-config", config)
    for _ in range(100):
        assert upstream.poll() is None
        with socket.socket() as probe:
            if probe.connect_ex(address) == 0:
                break
        time.sleep(.05)
    else:
        raise TimeoutError("isolated OIT did not start")
    govern = governance(home, env)
    headers = {"X-OIT-Client": "service", "X-OIT-Ledger": "trial", "Content-Type": "application/json"}
    sessions = {}
    for agent, operator in (("alice", "worker"), ("bot", "manager")):
        govern("create", id=agent, kind="user" if agent == "alice" else "dedicated", ledger="trial",
               operator=operator, **({} if agent == "alice" else {"owner": "alice", "department": "test"}))
        with urlopen(Request(oit + "/api/v1/_session/signin",
                             json.dumps(dict(operator=operator, password="abc123")).encode(), headers=headers)) as r:
            sessions[operator] = json.load(r)
    subprocess.run(["go", "test", "-count=1", "-run", "^TestConnect$", "./tests/management"],
                   env=dict(host, HOME=os.environ["HOME"], BIN=str(root), ZA46_OIT_PORT=str(address[1]),
                            ZA41_WORKER=sessions["worker"]["token"],
                            ZA41_MANAGER=sessions["manager"]["token"], ZA46_CSRF=sessions["worker"]["csrfToken"]), check=True)
    govern("activate", agent="alice", enabled=True)
    govern("template", name="reader", rules={"tool:oit": "allow"})
    govern("assign", scope="agent:alice", template="reader")
    govern("key", id="local", account="test", provider="script", secret=secrets.token_hex(16))
    govern("model", agent="alice", key="local", model="probe", rate=2)
    govern("framework", agent="alice", framework="freehand", native={}, expectedVersion=0)
    install(stack, src, host, govern, [root / "zagent-first-install", "-agent", "alice", "-disk", "256", "-version", "1"])
    path = root / "reference.sock"
    host["ZAGENT_AB_REFERENCE_SOCKET"] = str(path)
    tool = start(stack, dict(host, OIT_URL=oit, OIT_RELEASE_REPO=str(src), OIT_AGENT_KEY=caller,
                             ZAGENT_OIT_SEAL_KEY=seal.hex()), root / "oit-tools", "-ab-reference")
    for _ in range(100):
        if path.is_socket():
            break
        assert tool.poll() is None
        time.sleep(.05)
    assert path.is_socket()
    ledger = dict(host, PGDATABASE="ledger")
    doc = dict(ledger="trial", type="AB", number="AB-1")
    context = {"document": doc}
    if selection:
        # First row stays visible. The second loses access through the creator scope.
        sql(ledger, """INSERT INTO isolated.ebs_v VALUES (4,'AB-2','AB','20260102','A','manager');
                    INSERT INTO isolated.ebs_vr VALUES (4,'S1','W','CNY',15)""")
        context = {"selection": [dict(doc, number="AB-2", id="4"), dict(doc, id="1")]}

    def check_amount(number, voucher_id):
        request = Request(oit + "/api/v1/sup/v_ab/by-number/" + number,
                          headers={**headers, "Authorization": "Bearer " + sessions["worker"]["token"]})
        with urlopen(request) as res:
            stored = sql(ledger, f"SELECT amount::text FROM isolated.ebs_vr WHERE voucher_id={voucher_id}")
            assert [json.load(res)["nativeAmount"]] == stored

    check_amount("AB-1", 1)
    if selection:
        check_amount("AB-2", 4)
    with subprocess.Popen([root / "dispatch", "-config", config], env=host, stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE, text=True) as proc:
        print(json.dumps(context), file=proc.stdin, flush=True)
        assert proc.stdout.readline().strip() == "retry verified"
        sql(ledger, """INSERT INTO isolated.mup_user_limit VALUES(1,'worker','v_ab','visible_create_user_id');
                    INSERT INTO isolated.mup_user_limit_val VALUES(1,'manager')""")
        try:
            check_amount("AB-1", 1)
            raise AssertionError("AB still visible")
        except HTTPError as exc:
            assert exc.code == 404
        if selection:
            check_amount("AB-2", 4)
        trace, _ = proc.communicate("restricted\n", timeout=30)
        assert proc.returncode == 0 and tool.poll() is None
    assert sql(ledger, "SELECT create_user_id FROM isolated.ebs_v WHERE voucher_no='AB-1'") == ["worker"]
    # Delivery, first read and cross-entry retry each authorize every row in order.
    allowed = [dict(Number=row["number"], Allowed=True) for row in context.get("selection", [doc])]
    assert json.loads(trace) == allowed * 3 + allowed[:-1] + [dict(Number="AB-1", Allowed=False)]
    refs = "ab_selection" if selection else "ab_number"
    sent = sql(dict(host, PGDATABASE="channel"), f"""SELECT message_id,conversation_id,fingerprint,{refs}
        FROM oit_channel.first_send WHERE attempted AND entry='business'""")
    got = sql(dict(host, PGDATABASE="inbox"), f"""SELECT message_id,conversation,fingerprint,{refs}
        FROM freehand_messages WHERE agent='alice' AND reply='recorded'""")
    assert len(sent) == 1 and sent == got
    stored = sent[0].split("|", 3)[3]
    if selection:
        assert json.loads(stored) == context["selection"]
    else:
        assert stored == doc["number"]
    print(len(allowed), "AB references in order, one execution, retry read only, whole reply withheld")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--selection", action="store_true")
    with ExitStack() as stack:
        verify(stack, parser.parse_args().selection)
