"""Business 5. Run via report.sh with four empty quota volumes."""
import subprocess
from contextlib import ExitStack

from tests.freehand.linked import sql
from tests.rpc.collaboration import calls_log, install, prepare
from tests.tools.acceptance import docker

FRAMEWORK = {"worker": "freehand", "lead": "pi", "manager": "codex", "peer": "pi"}


def personnel(stack, **build):
    root, driver, govern = prepare(stack, "east", "tests/oit/identity.sql", **build)
    # Preserve D's per-agent schedule/reader policies. Only RPC needs shell.
    govern("template", name="runtime", rules={"tool:shell": "allow"})
    govern("assign", scope="department:rpc", template="runtime")
    for agent, framework in FRAMEWORK.items():
        govern("create", id=agent, kind="user", ledger="east", operator=agent,
               department="rpc" if framework != "freehand" else "finance")
    return root, driver, govern


def verify(stack):
    root, driver, govern = personnel(stack)
    with subprocess.Popen([root / "driver", "-test.timeout=120s"], env=driver, text=True,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        line = proc.stdout.readline().strip()
        assert line == "bound", line
        targets = install(stack, root, driver, govern, FRAMEWORK)
        for cid in targets.values():
            docker("exec", cid, "touch", "/workspace/check-report")
        print("continue", file=proc.stdin, flush=True)
        line = proc.stdout.readline().strip()
        assert line == "chain", line
        expected = {"worker": ["child 11.25 AB-1 worker-private"], "lead": ["aggregate 11.25 AB-1"],
                    "manager": ["via-lead 11.25"], "peer": []}

        def inputs():
            return {a: calls_log(cid).splitlines() for a, cid in targets.items()}

        assert inputs() == expected
        output, _ = proc.communicate("continue\n")
        assert proc.returncode == 0, output
    expected["worker"].append("direct 11.25 AB-1 worker-private")
    expected["manager"].append("direct-total 11.25")
    assert inputs() == expected
    rows = sql(driver, """SELECT t.occurrence,t.agent,coalesce(p.occurrence,''),t.dispatched_by
        FROM collaboration_tasks t LEFT JOIN collaboration_tasks p ON p.id=t.parent_id
        JOIN scheduler_batches b ON b.id=t.batch_id AND b.agent=t.agent AND b.collaboration_id=t.id
        WHERE b.state='done' AND b.attempt=1 AND b.operation_ref=t.id::text AND b.evidence='received'
        ORDER BY t.occurrence""")
    assert rows == ["child|worker|split|lead", "direct|worker|root|manager", "root|manager||manager",
                    "split|lead|root|manager"], rows
    print("four task links matched; six native turns; manager received totals only; peer received none")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
