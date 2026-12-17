"""Run once per framework on a private engine with fresh alice and bot quota volumes."""
import json
import os
import subprocess
import sys
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.linked import AGENTS, sql
from tests.runtime.first_install import prepare
from tests.runtime.host import cold_hot
from tests.tools.acceptance import docker


def verify(stack, framework, agent):
    host, env, govern, cmd = prepare(stack, agent, framework)
    probe = Path(host["PGHOST"]) / "probe"
    subprocess.run(["go", "test", "-c", "-o", probe, "./internal/freehandhost"], check=True)

    def presence(phase):
        subprocess.run([probe, "-test.run=^TestPersonalWake$"], env=dict(host, ZA40_WAKE=phase), check=True)

    if agent == "alice":
        presence("pending")
        assert not sql(env, "SELECT agent FROM sandbox_schedule")
    receipt = json.loads(subprocess.check_output(cmd, env=host))
    cid = receipt["containerId"]
    stack.callback(docker, "rm", "-fv", cid)
    current = govern("configuration", agent=agent)
    assert current["framework"] == receipt["framework"] == framework
    assert receipt["image"] == host["ZAGENT_IMAGE"] and receipt["valid"] and receipt["loaded"]
    assert current["appliedVersion"] == receipt["installedVersion"] == receipt["appliedVersion"] == 1
    assert sql(env, """SELECT container_id,digest FROM gov_loads
        JOIN sandbox_installations USING(agent,container_id,version,digest) WHERE version=1""") == [
        cid + "|" + current["digest"]
    ]
    saved = govern("framework", agent=agent, framework=framework, native={}, expectedVersion=1)
    assert saved["desiredVersion"] == 1
    subprocess.run(["createdb", "inbox"], env=host, check=True)

    def deliver(phase):
        if agent == "alice":
            presence(phase)
            if phase == "cold":
                assert docker("inspect", "-f", "{{.State.Status}}", cid) == "exited"
                presence("wake")
        subprocess.run([probe, "-test.run=^TestInstalledInbox$", "-test.timeout=45s"],
                       env=dict(host, ZA49_USER=str(int(agent == "alice")), ZA40_PHASE=phase), check=True)

    cold_hot(cid, deliver)
    docker("stop", "-t", "1", cid)
    if agent == "alice":
        govern("template", name="runtime", rules={"tool:shell": "deny"})
        presence("revoked")
    else:
        other = "pi" if framework == "codex" else "codex"
        govern("framework", agent=agent, framework=other, native={}, expectedVersion=1)
        pending = govern("configuration", agent=agent)
        assert pending["digest"] == current["digest"] and pending["desiredVersion"] == 2
        assert not pending.get("appliedVersion")
        deliver("pending")
    assert docker("inspect", "-f", "{{.State.Status}}", cid) == "exited"
    print(framework, agent, "installed, cold/hot turns and refusal verified", flush=True)


if __name__ == "__main__":
    framework = sys.argv[1]
    assert framework in ("pi", "codex")
    for agent in AGENTS:
        with ExitStack() as stack:
            verify(stack, framework, agent)
