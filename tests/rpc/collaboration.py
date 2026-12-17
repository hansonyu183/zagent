"""Private #120 + #121 + #122 integration tree only. Four fresh 256 MiB quota volumes."""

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


def verify(stack):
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
    for db, schema in (("postgres_grants", src / "internal/agentgrant/schema.sql"),
                       ("postgres_ledger", "tests/management/ledger.sql")):
        subprocess.run(["createdb", db], env=host, check=True)
        subprocess.run(["psql", "-Xq", "-v", "ON_ERROR_STOP=1", "-d", db, "-f", schema], env=host, check=True)
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = str(sock.getsockname()[1])
    (root / "config").write_text(json.dumps({
        "listen": "127.0.0.1:" + port,
        "ledgers": [dict(id="trial", driver="postgres", schema="isolated", dsn="dbname=postgres_ledger sslmode=disable")],
    }))
    driver = dict(host, ZA39_PORT=port, ZA39_DATABASE="postgres", ZA39_BIN=str(root))
    for agent, operator in (("alice", "worker"), ("bob", "manager")):
        govern("create", id=agent, department=agent, kind="user", ledger="trial", operator=operator)
    subprocess.run([root / "driver", "-test.run=^TestBindings$"], env=driver, check=True)
    for agent, owner in OWNERS.items():
        govern("create", id=agent, department=agent, kind="dedicated", owner=owner)
    govern("key", id="local", account="test", provider="script", secret=secrets.token_hex(16))
    govern("template", name="events", rules={"tool:scheduler": "allow"})
    shell_fixture(govern, [a for a, f in FRAMEWORK.items() if f != "freehand"])
    targets = {}
    for agent, framework in FRAMEWORK.items():
        govern("assign", scope="department:" + agent, template="events")
        govern("activate", agent=agent, enabled=True)
        govern("model", agent=agent, key="local", model="probe", rate=2)
        govern("framework", agent=agent, framework=framework, native={}, expectedVersion=0)
        receipt = json.loads(subprocess.check_output(
            [root / "first", "-agent", agent, "-version", "1", "-disk", "256"], env=host))
        cid = targets[agent] = receipt["containerId"]
        stack.callback(docker, "rm", "-fv", cid)
        assert receipt["framework"] == framework and receipt["appliedVersion"] == 1
        assert docker("inspect", "-f", "{{.HostConfig.NetworkMode}}", cid) == "none"
    assert len(set(targets.values())) == 4

    def evidence(pending):
        rows, calls = [], {a: [] for a in targets}
        for sender, target in RESPONDER.items():
            for mode in ("send", "pause", "revoke", "expire"):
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
        records = sql(host, """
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
            log = docker("exec", cid, "sh", "-ec", "if test -f collab.calls; then cat collab.calls; fi")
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


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
