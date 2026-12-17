"""Exclusive loopback image, one empty buyer quota volume, disposable synthetic cluster."""
import json
import os
import secrets
import shutil
import socket
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.linked import sql
from tests.freehand.quota import governance, management
from tests.tools.acceptance import docker


def verify(stack):
    assert not docker("ps", "-aq")
    settings = dict(ZAGENT_SOCKET=os.environ["ZAGENT_SOCKET"], ZAGENT_FREEHAND_GATEWAY="https://gateway.test/v1",
                    ZAGENT_IMAGE=docker("image", "inspect", "-f", "{{.Id}}", "za53:host"))
    oit = Path(os.environ["OIT_SRC"]).resolve()
    assert subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=oit, text=True).strip() == (
        "7c31386c0200c1d895a436dac12e310b9c5b155e")
    assert not subprocess.check_output(["git", "--no-optional-locks", "status", "--porcelain"], cwd=oit)
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = str(listener.getsockname()[1])
    root, env = management(stack, directory=None, OIT_URL="http://127.0.0.1:" + port, **settings)
    host = {**settings, **{k: env[k] for k in ("PATH", "PGUSER", "PGDATABASE", "PGHOST")},
            "ZA39_BIN": str(root), "ZA39_DATABASE": "postgres", "ZA39_PORT": port, "OIT_RELEASE_REPO": str(oit)}
    for name in ("postgres_east", "postgres_grants", "inbox"):
        subprocess.run(["createdb", name], env=host, check=True)
    for name, path in (("postgres_east", "tests/oit/identity.sql"),
                       ("postgres_grants", oit / "internal/agentgrant/schema.sql")):
        subprocess.run(["psql", "-Xq", "-d", name, "-v", "ON_ERROR_STOP=1", "-v", "amount=11.25", "-f", path],
                       env=host, check=True)
    (root / "config").write_text(json.dumps(dict(listen="127.0.0.1:" + port, ledgers=[
        dict(id="east", driver="postgres", schema="isolated", dsn="dbname=postgres_east")])))
    subprocess.run(["go", "build", "-mod=readonly", "-o", root / "oit", "./cmd/oit"], cwd=oit, check=True)
    subprocess.run(["go", "build", "-o", str(root) + "/", "./cmd/zagent-first-install", "./cmd/oit-tools"], check=True)
    # Same collaboration gate as the scheduler's TestTimeTask, only in this driver.
    src = root / "src"
    src.mkdir()
    for rev in (["HEAD"], ["3c0ff5d4e804cfce4d8ed3ea3c742b25e6feb133", "internal/collaboration"]):
        archive = subprocess.check_output(["git", "archive", *rev])
        subprocess.run(["tar", "-xf", "-"], cwd=src, input=archive, check=True)
    shutil.copy(src / "tests/recovery/testdata/task.go", src / "internal/scheduler")
    client = src / "internal/taskclient"
    shutil.copy(client / "testdata/receipt.go", client / "receipt_test.go")
    subprocess.run(["go", "test", "-race", "-tags", "collaboration", "-c", "-o", root / "driver",
                    "./internal/taskclient"], cwd=src, check=True)
    govern = governance(root, env)
    govern("create", kind="user", id="buyer", ledger="east", operator="worker", department="test")
    with subprocess.Popen([root / "driver", "-test.timeout=90s"], env=host, text=True,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        line = proc.stdout.readline().strip()
        assert line == "bound", line + (proc.stdout.read() if line != "bound" else "")
        govern("activate", agent="buyer", enabled=True)
        govern("template", name="read", rules={"tool:scheduler": "allow", "tool:oit": "allow"})
        govern("assign", scope="agent:buyer", template="read")
        govern("key", id="local", account="test", provider="script", secret=secrets.token_hex(16))
        govern("model", agent="buyer", key="local", model="probe", rate=2)
        govern("framework", agent="buyer", framework="freehand", native={}, expectedVersion=0)
        cid = json.loads(subprocess.check_output(
            [root / "zagent-first-install", "-agent", "buyer", "-disk", "256", "-version", "1"], env=host))["containerId"]
        stack.callback(docker, "rm", "-fv", cid)
        assert docker("inspect", "-f", "{{.HostConfig.NetworkMode}}", cid) == "none"
        output, _ = proc.communicate("installed\n")
        assert proc.returncode == 0, output
    assert docker("exec", cid, "cat", "/workspace/receipt.calls").splitlines() == ["work", "return"]
    checkpoint, = sql(host, """SELECT operation_ref FROM scheduler_batches b
        JOIN collaboration_tasks t ON t.id=b.collaboration_id AND t.batch_id=b.id AND t.agent=b.agent
        WHERE b.state='done' AND attempt=2 AND evidence=operation_ref
        AND operation_ref='ab:'||t.id::text||':'||b.id::text""")
    assert sql(dict(host, PGDATABASE="inbox"), """SELECT message_id,agent,ledger,operator_id,ab_number,turn,reply
        FROM freehand_messages WHERE native_session IS NOT NULL""") == [checkpoint + "|buyer|east|worker|AB-1|1|received"]
    print("one registered time batch, one tool call, one native return, reconciled on attempt 2")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
