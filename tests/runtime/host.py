"""Use the disposable loopback image and the same prerequisites as first_install."""

import json
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.linked import sql
from tests.runtime.first_install import prepare
from tests.tools.acceptance import docker, http


def cold_hot(cid, deliver):
    docker("stop", "-t", "1", cid)
    assert docker("inspect", "-f", "{{.HostConfig.NetworkMode}} {{.State.Status}}", cid) == "none exited"

    deliver("cold")
    state = ("inspect", "-f", "{{.State.Running}} {{.State.StartedAt}}", cid)
    started = docker(*state)
    assert started.startswith("true ")
    deliver("hot")
    assert docker(*state) == started


def installed(stack, agent):
    host, env, govern, cmd = prepare(stack, agent)
    cid = json.loads(subprocess.check_output(cmd, env=host))["containerId"]
    stack.callback(docker, "rm", "-fv", cid)
    port = env["ZAGENT_PORT"]
    token = http("/sessions", {"operator": "admin", "password": env["ZAGENT_PASSWORD"]}, port=port)["token"]

    def stop():
        http(f"/sandboxes/{agent}/stop", b"", token, 204, port)

    return host, govern, cid, stop


def verify(stack):
    host, govern, cid, stop = installed(stack, "bot")

    subprocess.run(["createdb", "inbox"], env=host, check=True)
    probe = Path(host["PGHOST"]) / "probe"
    subprocess.run(["go", "test", "-c", "-o", probe, "./internal/freehandhost"], check=True)

    args = [probe, "-test.run=^TestInstalledInbox$", "-test.timeout=90s"]

    def deliver(phase):
        subprocess.run(
            args,
            env={**host, "ZA40_PHASE": phase},
            check=True,
        )

    cold_hot(cid, deliver)
    pinned = stack.enter_context(subprocess.Popen(
        args, env={**host, "ZA40_PHASE": "pin"}, stdin=subprocess.PIPE, stdout=subprocess.PIPE))
    stack.callback(pinned.terminate)
    assert pinned.stdout.readline().strip() == b"PINNED"
    docker("exec", cid, "sh", "-ec", "echo keep > /workspace/marker")
    govern("framework", agent="bot", framework="freehand", native={"max_output_tokens": 256}, expectedVersion=1)
    assert not govern("configuration", agent="bot").get("appliedVersion")
    update = [Path(host["PGHOST"]) / "first", "-update-stopped", "-agent", "bot", "-version", "2"]
    state = ("inspect", "-f", "{{.State.Status}} {{.State.StartedAt}}", cid)
    before = docker(*state)
    assert subprocess.run(update, env=host, check=False, capture_output=True).returncode != 0
    assert docker(*state) == before
    stop()
    deliver("pending")
    assert docker("inspect", "-f", "{{.State.Status}}", cid) == "exited"
    assert sql(dict(host, PGDATABASE="inbox"), """
        SELECT count(*),count(DISTINCT native_session),count(reply)
        FROM freehand_messages WHERE agent='bot'
    """) == ["3|1|2"]
    receipt = json.loads(subprocess.check_output(update, env=host))
    current = govern("configuration", agent="bot")
    assert receipt["containerId"] == cid and receipt["loaded"] and receipt["digest"] == current["digest"]
    assert receipt["appliedVersion"] == current["appliedVersion"] == current["desiredVersion"] == 2
    assert docker("exec", cid, "cat", "/workspace/marker") == "keep"
    assert json.loads(docker("exec", cid, "cat", "/workspace/.freehand/config.json"))["max_output_tokens"] == 256
    out, _ = pinned.communicate(b"go\n", timeout=10)
    assert pinned.returncode == 0, out
    deliver("updated")
    assert sql(dict(host, PGDATABASE="inbox"), """
        SELECT count(*),count(DISTINCT native_session),count(reply)
        FROM freehand_messages WHERE agent='bot'
    """) == ["4|2|3"]
    print("same container and workspace, v2 loaded, stale command rejected, new turn completed")

    govern("framework", agent="bot", framework="freehand", native={}, expectedVersion=2)
    docker("exec", cid, "sh", "-ec", "cd /workspace/.freehand && rm config.json && mkdir config.json")
    stop()
    failed = subprocess.run([*update[:-1], "3"], env=host, check=False, capture_output=True)
    assert failed.returncode and b"installation refused" in failed.stderr, failed.stderr
    assert docker("inspect", "-f", "{{.State.Status}}", "zagent-bot") == "exited"
    assert not govern("configuration", agent="bot").get("appliedVersion")
    assert sql(host, """SELECT version FROM gov_loads JOIN sandbox_installations
        USING(agent,container_id,version,digest) JOIN sandbox_schedule USING(agent)
        WHERE agent='bot' AND NOT active""") == ["2"]
    print("v3 load failure left v2 receipts, stopped and unapplied")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
