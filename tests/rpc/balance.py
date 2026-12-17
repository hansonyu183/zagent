"""Run via balance.sh with fresh finance and procurement volumes."""
import json
import os
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.linked import sql
from tests.rpc.collaboration import calls_log, install, prepare
from tests.tools.acceptance import docker


def verify(stack):
    root, driver, govern = prepare(stack, "trial", "tests/oit/identity.sql")
    src = Path(os.environ["OIT_SRC"])
    (root / "signer").symlink_to(src.parent / "signer")
    driver["OIT_RELEASE_REPO"] = str(src)
    subprocess.run(["go", "build", "-o", root / "oit-tools", "./cmd/oit-tools"], check=True)
    subprocess.run(["psql", "-Xq", "-v", "ON_ERROR_STOP=1", "-d", "postgres_trial", "-f", "tests/oit/ds_012.sql"],
                   env=driver, check=True)
    config = json.loads((root / "config").read_text())
    config["ledgers"][0].update(reports=True, partyLedgers=True)
    (root / "config").write_text(json.dumps(config))
    govern("template", name="runtime", rules={"tool:shell": "allow"})
    for dept in ("buy", "finance"):
        govern("assign", scope="department:" + dept, template="runtime")
    with subprocess.Popen([root / "driver", "-test.run=^TestBalance$", "-test.timeout=90s"], env=driver,
                          text=True, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        line = proc.stdout.readline().strip()
        assert line == "bound", line + proc.stdout.read()
        targets = install(stack, root, driver, govern, {"finance": "codex", "procurement": "pi"})
        for cid in targets.values():
            docker("exec", cid, "touch", "/workspace/check-balance")
        print("continue", file=proc.stdin, flush=True)
        line = proc.stdout.readline().strip()
        assert line == "delivered", line + proc.stdout.read()
        assert calls_log(targets["procurement"]) == "total-only"
        output, _ = proc.communicate("continue\n")
        assert proc.returncode == 0, output
    assert calls_log(targets["finance"]).splitlines() == ["scoped", "scoped"]
    assert calls_log(targets["procurement"]) == "total-only"
    rows = sql(driver, """SELECT b.occurrence,r.state,b.state,b.evidence
        FROM collaboration_requests r JOIN collaboration_tasks t ON t.id=r.task_id
        JOIN scheduler_batches b ON b.id=t.batch_id AND b.collaboration_id=t.id
        WHERE b.attempt=2 AND b.operation_ref=r.id::text AND b.agent=r.responder
        AND r.requester='procurement' AND r.responder='finance' ORDER BY b.occurrence""")
    assert rows == ["balance|approved|done|received", "revoked|revoked|denied|"], rows
    print("two signed finance reads, one exact ds_012 balance input, no return after revocation")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
