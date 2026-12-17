"""Exclusive empty engine with a fresh za-data-alice quota volume and synthetic OIT."""

import os
import secrets
import subprocess
from contextlib import ExitStack

from tests.freehand.linked import OIT, bind, sql
from tests.freehand.quota import governance, management
from tests.tools.acceptance import docker


def install_personal(stack):
    assert not docker("ps", "-aq")
    settings = {k: os.environ[k] for k in ("ZAGENT_SOCKET", "ZAGENT_IMAGE")}
    settings["ZAGENT_FREEHAND_GATEWAY"] = "https://gateway.test/v1"
    root, env = management(stack, OIT_URL=OIT, **settings)
    govern = governance(root, env)
    bind(stack, root, env, govern)
    govern("key", id="local", account="test", provider="script", secret=secrets.token_hex(16))
    govern("model", agent="alice", key="local", model="probe", rate=2)
    govern("framework", agent="alice", framework="freehand", native={}, expectedVersion=0)
    host = {**settings, **{k: env[k] for k in ("PATH", "PGUSER", "PGDATABASE", "PGHOST")}}
    probe = root / "wake"
    subprocess.run(["go", "test", "-c", "-o", probe, "./internal/freehandhost"], check=True)

    def run(phase):
        subprocess.run(
            [probe, "-test.run=^TestPersonalWake$", "-test.timeout=45s"],
            env={**host, "ZA40_WAKE": phase},
            check=True,
        )

    run("install")
    cid = docker("inspect", "-f", "{{.Id}}", "zagent-alice")
    stack.callback(docker, "rm", "-fv", cid)
    return host, govern, cid, run


def verify(stack):
    env, govern, cid, run = install_personal(stack)
    docker("stop", "-t", "1", cid)
    schedule = "SELECT active,touched FROM sandbox_schedule WHERE agent='alice'"
    before = sql(env, schedule)
    run("cold")
    assert sql(env, schedule) == before
    assert docker("inspect", "-f", "{{.State.Status}}", cid) == "exited"
    run("wake")
    state = ("inspect", "-f", "{{.State.StartedAt}}", cid)
    started = docker(*state)
    run("wake")
    assert docker(*state) == started
    before = sql(env, schedule)
    assert before[0].startswith("t|")
    run("hot")
    with subprocess.Popen(
        ["docker", "-H", "unix://" + env["ZAGENT_SOCKET"], "exec", "-i", cid,
         "flock", "-x", ".freehand/runtime.lock", "sh", "-c", "echo locked; cat"],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE,
    ) as busy:
        assert busy.stdout.readline() == b"locked\n"
        run("busy")
    assert sql(env, schedule) == before
    docker("exec", cid, "test", "!", "-e", "/workspace/.freehand/sessions")
    assert sql(env, "SELECT to_regclass('freehand_messages') IS NULL") == ["t"]
    docker("stop", "-t", "1", cid)
    govern("model", agent="alice", key="local", model="changed", rate=2)
    run("pending")
    assert sql(env, "SELECT version FROM gov_frameworks WHERE agent='alice'") == ["1"]
    assert docker("inspect", "-f", "{{.State.Status}}", cid) == "exited"
    print("cold status, cold and repeated wake, hot and busy probes, stale refusal verified")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
