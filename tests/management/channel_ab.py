"""AB-only fixture in a disposable integration tree. See docs/oit-entry.md."""

import json
import os
import secrets
import socket
import subprocess
import time
from contextlib import ExitStack
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from tests.freehand.linked import OIT, OIT_ADDR, sql, start
from tests.freehand.quota import governance, management
from tests.management.channel import build, install
from tests.tools.acceptance import docker


def verify(stack):
    assert not docker("ps", "-aq")
    root, src = build(stack, "ab")
    settings = {k: os.environ[k] for k in ("ZAGENT_SOCKET", "ZAGENT_IMAGE")}
    settings["ZAGENT_FREEHAND_GATEWAY"] = "https://gateway.test/v1"
    home, env = management(stack, OIT_URL=OIT, **settings)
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
    config.write_text(json.dumps({"listen": OIT.removeprefix("http://"), "ledgers": [
        dict(id="trial", driver="postgres", schema="isolated", dsn="dbname=ledger")]}))
    caller, seal = secrets.token_hex(32), secrets.token_bytes(32)
    (root / "caller").write_text(caller)
    (root / "seal").write_bytes(seal)
    with socket.socket() as port:
        port.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        port.bind(OIT_ADDR)
        port.listen()
    upstream = start(stack, dict(host, OIT_AGENT_DSN="dbname=grants", OIT_AGENT_KEY=caller),
                     root / "oit", "-config", config)
    for _ in range(100):
        assert upstream.poll() is None
        with socket.socket() as probe:
            if probe.connect_ex(OIT_ADDR) == 0:
                break
        time.sleep(.05)
    govern = governance(home, env)
    headers = {"X-OIT-Client": "service", "X-OIT-Ledger": "trial", "Content-Type": "application/json"}
    sessions = {}
    for agent, operator in (("alice", "worker"), ("bot", "manager")):
        govern("create", id=agent, kind="user" if agent == "alice" else "dedicated", ledger="trial",
               operator=operator, **({} if agent == "alice" else {"owner": "alice", "department": "test"}))
        with urlopen(Request(OIT + "/api/v1/_session/signin",
                             json.dumps(dict(operator=operator, password="abc123")).encode(), headers=headers)) as r:
            sessions[operator] = json.load(r)
    subprocess.run(["go", "test", "-count=1", "-run", "^TestConnect$", "./tests/management"],
                   env=dict(host, HOME=os.environ["HOME"], BIN=str(root), ZA41_WORKER=sessions["worker"]["token"],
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
    tool = start(stack, dict(host, OIT_URL=OIT, OIT_RELEASE_REPO=str(src), OIT_AGENT_KEY=caller,
                             ZAGENT_OIT_SEAL_KEY=seal.hex()), root / "oit-tools", "-ab-reference")
    for _ in range(100):
        if path.is_socket():
            break
        assert tool.poll() is None
        time.sleep(.05)
    assert path.is_socket()
    request = Request(OIT + "/api/v1/sup/v_ab/by-number/AB-1",
                      headers={**headers, "Authorization": "Bearer " + sessions["worker"]["token"]})
    ledger = dict(host, PGDATABASE="ledger")
    with urlopen(request) as res:
        assert [json.load(res)["nativeAmount"]] == sql(ledger, "SELECT amount::text FROM isolated.ebs_vr WHERE voucher_id=1")
    with subprocess.Popen([root / "dispatch", "-config", config], env=host, stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE, text=True) as proc:
        assert proc.stdout.readline().strip() == "retry verified"
        sql(ledger, """INSERT INTO isolated.mup_user_limit VALUES(1,'worker','v_ab','visible_create_user_id');
                    INSERT INTO isolated.mup_user_limit_val VALUES(1,'manager')""")
        try:
            urlopen(request).close()
            raise AssertionError("AB still visible")
        except HTTPError as exc:
            assert exc.code == 404
        proc.communicate("restricted\n", timeout=30)
        assert proc.returncode == 0 and tool.poll() is None
    assert sql(ledger, "SELECT create_user_id FROM isolated.ebs_v WHERE voucher_no='AB-1'") == ["worker"]
    sent = sql(dict(host, PGDATABASE="channel"), """SELECT message_id,conversation_id,fingerprint
        FROM oit_channel.first_send WHERE attempted AND entry='business' AND ab_number='AB-1'""")
    got = sql(dict(host, PGDATABASE="inbox"), """SELECT message_id,conversation,fingerprint
        FROM freehand_messages WHERE agent='alice' AND ab_number='AB-1' AND reply='recorded'""")
    assert len(sent) == 1 and sent == got
    print("one matching AB handoff, retry read only, original access 200 -> 404")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
