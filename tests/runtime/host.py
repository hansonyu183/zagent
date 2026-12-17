"""Use the disposable loopback image and the same prerequisites as first_install."""

import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.linked import sql
from tests.runtime.first_install import run
from tests.tools.acceptance import docker


def cold_hot(cid, deliver):
    docker("stop", "-t", "1", cid)
    assert docker("inspect", "-f", "{{.HostConfig.NetworkMode}} {{.State.Status}}", cid) == "none exited"

    deliver("cold")
    state = ("inspect", "-f", "{{.State.Running}} {{.State.StartedAt}}", cid)
    started = docker(*state)
    assert started.startswith("true ")
    deliver("hot")
    assert docker(*state) == started


def verify(stack):
    host, govern, cid = run(stack)
    subprocess.run(["createdb", "inbox"], env=host, check=True)
    probe = Path(host["PGHOST"]) / "probe"
    subprocess.run(["go", "test", "-c", "-o", probe, "./internal/freehandhost"], check=True)

    def deliver(phase):
        subprocess.run(
            [probe, "-test.run=^TestInstalledInbox$", "-test.timeout=45s"],
            env={**host, "ZA40_PHASE": phase},
            check=True,
        )

    cold_hot(cid, deliver)
    govern("framework", agent="bot", framework="freehand", native={"max_output_tokens": 256}, expectedVersion=1)
    assert not govern("configuration", agent="bot").get("appliedVersion")
    docker("stop", "-t", "1", cid)
    deliver("pending")
    assert docker("inspect", "-f", "{{.State.Status}}", cid) == "exited"
    assert sql(dict(host, PGDATABASE="inbox"), """
        SELECT count(*),count(DISTINCT native_session),count(reply)
        FROM freehand_messages WHERE agent='bot'
    """) == ["3|1|2"]
    print("cold + hot resumed one session, uninstalled revision stayed stopped and unresolved")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
