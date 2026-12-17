"""Probe only the dedicated offline sandbox, without creating a native session."""

import os
import subprocess
import tempfile
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.acceptance import docker
from tests.freehand.configuration import offline_sandbox
from tests.rpc.inbox import configure


def verify(stack, framework, probe):
    cid = offline_sandbox(stack, "za49:dispatch-" + framework, agent="alice", cold_command=("sleep", "infinity"))
    digest = configure(cid, "gpt-5.4")

    def check(phase):
        subprocess.run(
            [probe, "-test.run=^TestProbe$"],
            env=dict(os.environ, ZA49_PROBE=phase, ZA49_TARGET=cid, ZA49_DIGEST=digest),
            check=True,
        )

    check("cold")
    docker("start", cid)
    files = ("exec", cid, "find", "/workspace", "-printf", "%p %s %T@\n")
    before = docker(*files)
    check("ready")
    assert docker(*files) == before
    docker("exec", "-d", cid, "flock", "-x", ".runtime.lock", "sh", "-c", "touch /tmp/held; sleep 30")
    docker("exec", cid, "sh", "-ec", "for i in $(seq 50); do test ! -f /tmp/held || exit 0; sleep .1; done; exit 1")
    check("busy")
    docker("stop", "-t", "1", cid)
    check("cold")
    assert docker("inspect", "-f", "{{.State.Status}}", cid) == "exited"
    print(framework, "created, ready, busy, exited verified", flush=True)


if __name__ == "__main__":
    assert os.environ["DOCKER_HOST"] == "unix://" + os.environ["ZAGENT_SOCKET"]
    with tempfile.TemporaryDirectory() as root:
        probe = Path(root) / "probe"
        subprocess.run(["go", "test", "-race", "-c", "-o", probe, "./adapters/rpc"], check=True)
        for name in ("codex", "pi"):
            with ExitStack() as stack:
                verify(stack, name, probe)
