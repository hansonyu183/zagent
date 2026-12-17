"""Stop after a signed claim commits, before its command reaches the installer."""
from contextlib import ExitStack
from pathlib import Path
import subprocess

from tests.freehand.linked import sql
from tests.runtime.host import installed
from tests.tools.acceptance import docker


def verify(stack):
    host, _, cid, stop = installed(stack, "alice")
    subprocess.run(["createdb", "inbox"], env=host, check=True)
    probe = Path(host["PGHOST"]) / "probe"
    subprocess.run(["go", "test", "-race", "-c", "-o", probe, "./internal/freehandhost/local"], check=True)
    worker = stack.enter_context(subprocess.Popen(
        [probe, "-test.run=^TestProbe$", "-test.timeout=90s"], env=dict(host, ZA40_PROBE="boot"),
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True))
    stack.callback(worker.terminate)
    private = dict(host, PGDATABASE="inbox")
    records = """SELECT message_id,turn,reply FROM freehand_messages ORDER BY message_id"""
    assert worker.stdout.readline().strip() == "claimed"
    assert sql(private, records) == ["done|1|recorded", "pending||"]
    stop()
    print("ok", file=worker.stdin, flush=True)
    assert worker.stdout.readline().strip() == "read"
    assert docker("inspect", "-f", "{{.State.Status}}", cid) == "exited"
    assert sql(host, "SELECT active FROM sandbox_schedule WHERE agent='alice'") == ["f"]
    docker("start", cid)
    output, _ = worker.communicate("ok\n", timeout=40)
    assert worker.returncode == 0, output
    assert sql(private, records) == ["done|1|recorded", "fresh|1|recorded", "pending||"]
    print("signed read without wake, pending retained, stale entry refused, fresh delivery completed")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
