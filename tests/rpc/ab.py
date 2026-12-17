"""Cold personal RPC sandbox, signed AB selection and current visibility."""

import os
from contextlib import ExitStack

from tests.freehand.ab import exercise
from tests.freehand.acceptance import docker
from tests.freehand.configuration import offline_sandbox
from tests.freehand.firstsend import source
from tests.freehand.inbox import private_database
from tests.rpc.inbox import configure


def verify(stack, framework):
    src = source()
    root, env = private_database(stack, None)
    cid = offline_sandbox(
        stack, "za49:ab-" + framework, agent="buyer",
        cold_command=("python", "/tmp/capture.py", "--inbox", "ab"),
    )
    configure(cid, "gpt-5.4")
    assert docker("inspect", "-f", "{{.State.Status}} {{.HostConfig.NetworkMode}}", cid) == "created none"
    env.update(ZA49_TARGET=cid, ZAGENT_IMAGE=docker("inspect", "-f", "{{.Image}}", cid))
    exercise(src, root, env)
    assert docker("exec", cid, "cat", "/workspace/calls").splitlines() == ["recorded", "continued"]
    print(docker("exec", cid, framework, "--version"), "cold and hot AB delivery verified", flush=True)


if __name__ == "__main__":
    assert os.environ["DOCKER_HOST"] == "unix://" + os.environ["ZAGENT_SOCKET"]
    for name in ("codex", "pi"):
        with ExitStack() as stack:
            verify(stack, name)
