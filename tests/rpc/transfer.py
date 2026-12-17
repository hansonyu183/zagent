"""Only the pinned transfer combination in transfer.sh, with fresh report volumes."""
import subprocess
from contextlib import ExitStack

from tests.freehand.linked import sql
from tests.rpc.collaboration import calls_log, install, processes, wait_marker
from tests.rpc.report import FRAMEWORK, personnel
from tests.tools.acceptance import docker


def verify(stack):
    root, driver, govern = personnel(stack, suite="./internal/management", tags="collaboration,transfer")
    with subprocess.Popen([root / "driver", "-test.run=^TestPersonnelDispatch$", "-test.timeout=90s"],
                          env=driver, text=True, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        def phase(want):
            line = proc.stdout.readline().strip()
            assert line == want, line + proc.stdout.read()

        phase("bound")
        targets = install(stack, root, driver, govern, FRAMEWORK)
        peer = targets["peer"]
        before = processes(peer)
        print("continue", file=proc.stdin, flush=True)
        phase("running")
        parent_call = "handoff return pong-handoff"
        assert calls_log(targets["manager"]) == parent_call
        for agent in ("lead", "worker"):
            wait_marker(targets[agent], "collab.calls")
        wait_marker(peer, "running")
        live = processes(peer) - before
        assert {"python", FRAMEWORK["peer"], "sleep"} <= {name for _, name in live}, live
        print("continue", file=proc.stdin, flush=True)
        phase("stopped")
        assert processes(peer) == before
        docker("exec", peer, "sh", "-ec", "test -s running && test ! -e late")
        stopped = sql(driver, """SELECT t.agent,t.owner,b.executor,b.attempt,b.state FROM collaboration_tasks t
            JOIN scheduler_batches b ON b.id=t.batch_id AND b.collaboration_id=t.id
            JOIN collaboration_tasks p ON p.id=t.parent_id AND p.owner=t.dispatched_by
            JOIN scheduler_batches dst ON dst.id=p.batch_id AND dst.collaboration_id=p.id
            WHERE p.occurrence='root' AND p.agent='manager' AND dst.operation_ref=p.id::text
            AND dst.state='running' AND t.occurrence='handoff' AND t.transfer_id=b.execution_transfer AND t.accepted_at IS NOT NULL
            AND t.withdrawn_at IS NOT NULL AND b.operation_ref=t.id::text AND b.expires IS NULL AND b.evidence=''""")
        assert stopped == ["lead|peer|peer|2|cancelled"]
        for agent in ("lead", "worker"):
            docker("exec", targets[agent], "touch", "release")
        output, _ = proc.communicate("continue\n")
        assert proc.returncode == 0, output
    completed = sql(driver, """SELECT agent,occurrence FROM scheduler_batches WHERE state='done'
        AND evidence='received' AND operation_ref=collaboration_id::text ORDER BY agent""")
    assert completed == ["lead|source", "manager|root", "worker|other"]
    assert {a: calls_log(cid) for a, cid in targets.items()} == {
        "lead": "source-late work ping", "worker": "other-late work ping",
        "peer": "handoff work private\nhandoff work interrupt", "manager": parent_call}
    print("one report to original parent; peer attempt 2 interrupted; both controls completed; no late delivery")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
