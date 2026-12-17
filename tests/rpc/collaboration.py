"""Private #72 + #122 integration tree only. Four fresh 256 MiB quota volumes."""

import argparse
import json
import os
import secrets
import socket
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.linked import sql
from tests.freehand.quota import governance, management
from tests.rpc.acceptance import shell_fixture
from tests.tools.acceptance import docker

FRAMEWORK = {"alice": "codex", "bob": "pi", "buyer": "freehand", "audit": "pi"}
# Independent SQL and sandbox expectations, not read from the approval driver.
RESPONDER = {"alice": "bob", "bob": "buyer", "audit": "alice", "buyer": "audit"}
OWNERS = {"buyer": "alice", "audit": "bob"}


def calls_log(cid):
    return docker("exec", cid, "sh", "-ec", "if test -f collab.calls; then cat collab.calls; fi")


def prepare(stack, ledger, schema):
    assert not docker("ps", "-aq")
    settings = dict(ZAGENT_SOCKET=os.environ["ZAGENT_SOCKET"], ZAGENT_RPC_GATEWAY="https://gateway.test/v1",
                    ZAGENT_FREEHAND_GATEWAY="https://gateway.test/v1")
    for name, key in (("freehand", "ZAGENT_IMAGE"), ("codex", "ZAGENT_CODEX_IMAGE"), ("pi", "ZAGENT_PI_IMAGE")):
        settings[key] = docker("image", "inspect", "-f", "{{.Id}}", "za49:host-" + name)
    root, env = management(stack, directory=None, **settings)
    govern = governance(root, env)
    host = {**settings, **{k: env[k] for k in ("PATH", "PGUSER", "PGDATABASE", "PGHOST")}}
    src = Path(os.environ["OIT_SRC"]).resolve()
    subprocess.run(["go", "build", "-mod=readonly", "-o", root / "oit", "./cmd/oit"], cwd=src, check=True)
    subprocess.run(["go", "build", "-o", root / "first", "./cmd/zagent-first-install"], check=True)
    subprocess.run(["go", "test", "-race", "-tags", "collaboration", "-c", "-o", root / "driver",
                    "./tests/rpc"], check=True)
    for db, path in (("postgres_grants", src / "internal/agentgrant/schema.sql"), ("postgres_" + ledger, schema)):
        subprocess.run(["createdb", db], env=host, check=True)
        subprocess.run(["psql", "-Xq", "-v", "ON_ERROR_STOP=1", "-d", db, "-v", "amount=11.25", "-f", path], env=host, check=True)
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = str(sock.getsockname()[1])
    (root / "config").write_text(json.dumps({
        "listen": "127.0.0.1:" + port,
        "ledgers": [dict(id=ledger, driver="postgres", schema="isolated", dsn=f"dbname=postgres_{ledger} sslmode=disable")],
    }))
    driver = dict(host, ZA39_PORT=port, ZA39_DATABASE="postgres", ZA39_BIN=str(root))
    return root, driver, govern


def install_one(stack, root, host, agent, framework, *, cwd=None):
    receipt = json.loads(subprocess.check_output(
        [root / "first", "-agent", agent, "-version", "1", "-disk", "256"], env=host, cwd=cwd))
    cid = receipt["containerId"]
    stack.callback(docker, "rm", "-fv", cid)
    assert receipt["loaded"] and receipt["framework"] == framework and receipt["appliedVersion"] == 1
    assert docker("inspect", "-f", "{{.HostConfig.NetworkMode}}", cid) == "none"
    return receipt


def install(stack, root, host, govern, frameworks):
    govern("key", id="local", account="test", provider="script", secret=secrets.token_hex(16))
    targets = {}
    for agent, framework in frameworks.items():
        govern("model", agent=agent, key="local", model="probe", rate=2)
        govern("framework", agent=agent, framework=framework, native={}, expectedVersion=0)
        targets[agent] = install_one(stack, root, host, agent, framework)["containerId"]
    assert len(set(targets.values())) == len(frameworks)
    return targets


def verify(stack, scenario, signed):
    root, driver, govern = prepare(stack, "trial", "tests/management/ledger.sql")
    src = Path(os.environ["OIT_SRC"]).resolve()
    for agent, operator in (("alice", "worker"), ("bob", "manager")):
        home = root / operator
        home.mkdir()
        (home / "config").symlink_to(root / "config")
        (home / "signer").symlink_to(src.parent / operator)
        govern("create", id=agent, department=agent, kind="user", ledger="trial", operator=operator)
    subprocess.run([root / "driver", "-test.run=^TestBindings$"], env=driver, check=True)
    for agent, owner in OWNERS.items():
        govern("create", id=agent, department=agent, kind="dedicated", owner=owner)
    govern("template", name="events", rules={"tool:scheduler": "allow"})
    shell_fixture(govern, [a for a, f in FRAMEWORK.items() if f != "freehand"])
    for agent in FRAMEWORK:
        govern("assign", scope="department:" + agent, template="events")
        govern("activate", agent=agent, enabled=True)
    targets = install(stack, root, driver, govern, FRAMEWORK)

    if scenario:
        verify_withdrawal(root, driver, targets, scenario)
        return

    modes = ("revoke", "send") if signed else ("pause", "revoke", "send", "expire")
    driver["ZA49_MODES"] = ",".join(modes)

    def evidence(pending):
        rows, calls = [], {a: [] for a in targets}
        for sender, target in RESPONDER.items():
            for mode in modes:
                task = sender + "-" + mode
                state = "pending" if pending else ("revoked" if mode == "revoke" else "approved")
                actor = "" if pending else OWNERS.get(target, target)
                paused = "t" if not pending and mode == "pause" else "f"
                batch = "waiting" if pending else {"send": "done", "expire": "held"}.get(mode, "denied")
                attempt = "1" if pending else ("3" if mode == "expire" else "2")
                rows.append("|".join((task, sender, target, state, actor, paused, batch, attempt)))
                if not pending:
                    calls[target].append(f"{task} work ping")
                    if mode == "send":
                        calls[sender].append(f"{task} return pong-{task}")
        records = sql(driver, """
            SELECT r.id,r.task_id,b.id,b.occurrence,r.requester,r.responder,r.state,r.decided_by,t.paused,b.state,b.attempt
            FROM collaboration_requests r JOIN collaboration_tasks t ON t.id=r.task_id
            JOIN scheduler_batches b ON (b.id,b.agent,b.plan,b.occurrence)=(t.batch_id,t.agent,t.plan,t.occurrence)
            WHERE t.owner=r.responder AND b.agent=r.responder AND b.plan='echo'
              AND b.collaboration_id=t.id AND b.expires IS NULL
              AND b.operation_ref=CASE WHEN r.state='pending' THEN '' ELSE r.id::text END
              AND (b.evidence='received')=(b.state='done')
              AND (r.decided_at IS NULL)=(r.state='pending') AND (r.stopped_at IS NOT NULL)=(r.state='revoked')
              AND r.scope::text NOT LIKE '%pong-%'
            ORDER BY b.occurrence
        """)
        ids = [line.split("|", 3) for line in records]
        assert [row[3] for row in ids] == sorted(rows)
        links = [row[:3] for row in ids]
        for agent, cid in targets.items():
            log = calls_log(cid)
            assert sorted(log.splitlines()) == sorted(calls[agent]), agent
        print("SQL and isolated calls matched", len(rows), sum(map(len, calls.values())), flush=True)
        return links

    with subprocess.Popen([root / "driver", "-test.run=^TestHandoff$", "-test.timeout=120s"], env=driver,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as proc:
        assert proc.stdout.readline().strip() == "pending"
        links = evidence(True)
        output, _ = proc.communicate("continue\n")
        assert proc.returncode == 0, output
    assert evidence(False) == links


def verify_withdrawal(root, driver, targets, scenario):
    cross = scenario == "Dispatch"

    def processes(agent):
        lines = docker("top", targets[agent], "-eo", "pid,comm").splitlines()
        return {tuple(line.split(maxsplit=1)) for line in lines[1:]}

    def wait_marker(agent):
        marker = "collab.calls" if agent == "buyer" else "running"
        docker("exec", targets[agent], "sh", "-ec",
               f"for i in $(seq 80); do test ! -s {marker} || exit 0; sleep .1; done; exit 1")

    baseline = {a: processes(a) for a in (("alice",) if cross else ("alice", "bob"))}
    with subprocess.Popen([root / "driver", f"-test.run=^Test{scenario}$", "-test.timeout=90s"], env=driver,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as proc:
        for agent in (("alice",) if cross else ("bob", "buyer", "alice")):
            cid = targets[agent]
            for phase in ("running", "fenced"):
                line = proc.stdout.readline().strip()
                assert line == phase + " " + agent, line
                if phase == "running":
                    wait_marker(agent)
                    if cross:
                        wait_marker("buyer")
                    if agent != "buyer":
                        running = processes(agent) - baseline[agent]
                        assert {"python", FRAMEWORK[agent], "sleep"} <= {name for _, name in running}, running
                else:
                    assert sql(driver, f"""SELECT state FROM scheduler_batches WHERE agent='{agent}'
                        AND occurrence<>'parent'""") == ["cancelled"]
                    if agent == "buyer":
                        docker("exec", cid, "touch", "release")
                print("continue", file=proc.stdin, flush=True)
        if cross:
            line = proc.stdout.readline().strip()
            assert line == "resume control", line
            assert sql(driver, "SELECT state FROM scheduler_batches WHERE agent='buyer'") == ["running"]
            docker("exec", targets["buyer"], "touch", "release")
            print("continue", file=proc.stdin, flush=True)
        out, _ = proc.communicate()
        assert proc.returncode == 0, out
    for agent in baseline:
        cid = targets[agent]
        live = processes(agent)
        assert live == baseline[agent], live
        docker("exec", cid, "sh", "-ec", "test -s running && test ! -e late")
    rows = sql(driver, """
        SELECT t.agent,p.agent,r.requester,b.attempt,b.operation_ref=r.id::text
        FROM collaboration_requests r JOIN collaboration_tasks t ON t.id=r.task_id
        JOIN collaboration_tasks p ON p.id=t.parent_id
        JOIN scheduler_batches b ON b.collaboration_id=t.id AND b.id=t.batch_id
        JOIN scheduler_batches root ON root.collaboration_id=p.id AND root.id=p.batch_id
        WHERE t.dispatched_by=p.agent AND t.owner=r.responder AND t.withdrawn_at IS NOT NULL
          AND p.withdrawn_at IS NOT NULL AND r.state='revoked' AND r.stopped_at IS NOT NULL
          AND b.state='cancelled' AND root.state='cancelled' AND b.expires IS NULL AND b.evidence=''
        ORDER BY t.agent
    """)
    if cross:
        assert rows == ["alice|bob|bob|2|t"], rows
        assert sql(driver, """SELECT b.state,b.attempt,b.evidence,r.state
            FROM scheduler_batches b JOIN collaboration_requests r ON r.task_id=b.collaboration_id
            WHERE b.agent='buyer'""") == ["done|2|received|approved"]
        expected = {"alice": "bob-interrupt work interrupt", "bob": "bob-late return pong-bob-late",
                    "buyer": "bob-late work ping", "audit": ""}
    else:
        assert rows == ["alice|alice|audit|2|t", "bob|bob|alice|2|t", "buyer|buyer|bob|2|t"], rows
        expected = {"alice": "audit-interrupt work interrupt", "bob": "alice-interrupt work interrupt",
                    "buyer": "bob-late work ping", "audit": ""}
    for agent, cid in targets.items():
        log = calls_log(cid)
        assert log == expected[agent], (agent, log)
    print("withdrawal SQL, native exits and isolated calls matched", rows)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    group = parser.add_mutually_exclusive_group()
    group.add_argument("--withdraw", dest="scenario", action="store_const", const="Withdraw")
    group.add_argument("--dispatch", dest="scenario", action="store_const", const="Dispatch")
    group.add_argument("--signed", action="store_true", help="only signed approval, return and revocation")
    args = parser.parse_args()
    with ExitStack() as stack:
        verify(stack, args.scenario, args.signed)
