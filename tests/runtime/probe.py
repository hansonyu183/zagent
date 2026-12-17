"""Local receiver probe on a disposable engine prepared for tests.runtime.user_install."""

import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.linked import sql
from tests.runtime.first_install import run
from tests.tools.acceptance import docker


class Fixture(ExitStack):
    def enter_context(self, cm):
        if isinstance(cm, subprocess.Popen) and Path(cm.args[0]).name == "zagent":
            self.manager = cm
        return super().enter_context(cm)


def verify(stack):
    host, _, cid = run(stack, "alice")
    stack.manager.terminate()
    stack.manager.wait(timeout=10)
    subprocess.run(["createdb", "inbox"], env=host, check=True)
    probe = Path(host["PGHOST"]) / "probe"
    subprocess.run(["go", "test", "-c", "-o", probe, "./internal/freehandhost/local"], check=True)

    def check(phase):
        subprocess.run(
            [probe, "-test.run=^TestProbe$", "-test.timeout=30s"],
            env={**host, "ZA40_PROBE": phase},
            check=True,
        )

    schedule = "SELECT active,touched FROM sandbox_schedule WHERE agent='alice'"
    before = sql(host, schedule)
    docker("stop", "-t", "1", cid)
    check("cold")
    assert docker("inspect", "-f", "{{.State.Status}}", cid) == "exited"
    docker("start", cid)
    docker("pause", cid)
    try:
        check("paused")
    finally:
        docker("unpause", cid)
    check("hot")
    inbox = dict(host, PGDATABASE="inbox")
    assert sql(inbox, "SELECT count(*) FROM freehand_messages") == ["0"]
    sql(inbox, "ALTER TABLE freehand_messages RENAME COLUMN payable_filters TO absent")
    check("missing")
    sql(inbox, "ALTER TABLE freehand_messages RENAME COLUMN absent TO payable_filters")
    sql(inbox, "ALTER TABLE freehand_messages RENAME TO unavailable")
    check("missing")
    assert sql(host, schedule) == before
    docker("exec", cid, "test", "!", "-e", "/workspace/.freehand/sessions")
    print("manager stopped, cold verified, paused and missing Inbox refused, hot private read, no messages")


if __name__ == "__main__":
    with Fixture() as stack:
        verify(stack)
