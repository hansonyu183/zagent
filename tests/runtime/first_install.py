"""Exclusive empty engine with a fresh za-data-bot quota volume and synthetic OIT."""
import json
import os
import secrets
import subprocess
from contextlib import ExitStack

from tests.freehand.linked import OIT, bind, sql
from tests.freehand.quota import governance, management
from tests.scheduler.acceptance import wait
from tests.tools.acceptance import docker, http


def run(stack):
    assert not docker("ps", "-aq")
    settings = {k: os.environ[k] for k in ("ZAGENT_SOCKET", "ZAGENT_IMAGE")}
    settings["ZAGENT_FREEHAND_GATEWAY"] = "https://gateway.test/v1"
    root, env = management(stack, OIT_URL=OIT, **settings)
    govern = governance(root, env)
    bind(stack, root, env, govern)
    govern("key", id="local", account="test", provider="script", secret=secrets.token_hex(16))
    govern("model", agent="bot", key="local", model="probe", rate=2)
    govern("framework", agent="bot", framework="freehand", native={}, expectedVersion=0)
    desired = govern("configuration", agent="bot")
    assert desired["desiredVersion"] == 1 and not desired.get("appliedVersion")
    port = env["ZAGENT_PORT"]
    token = http("/sessions", {"operator": "admin", "password": env["ZAGENT_PASSWORD"]}, port=port)["token"]
    subprocess.run(["go", "build", "-o", root / "first", "./cmd/zagent-first-install"], check=True)
    host = {**settings, **{k: env[k] for k in ("PATH", "PGUSER", "PGDATABASE", "PGHOST")}}
    cmd = [root / "first", "-agent", "bot", "-disk", "256", "-version", "1"]

    # Block the actual governance registration after native loading.
    lock = stack.enter_context(subprocess.Popen(
        ["psql", "-XqAt"], env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True))
    print("BEGIN; LOCK TABLE gov_loads IN SHARE MODE; SELECT 1;", file=lock.stdin, flush=True)
    assert lock.stdout.readline().strip() == "1"
    proc = stack.enter_context(subprocess.Popen(cmd, env=host, stdout=subprocess.PIPE))
    stack.callback(proc.terminate)
    wait(lambda: proc.poll() is not None or sql(env,
         "SELECT 1 FROM pg_locks WHERE relation='gov_loads'::regclass AND NOT granted"), 30)
    assert proc.poll() is None
    assert docker("inspect", "-f", "{{.State.Running}}", "za-stage-bot") == "true"
    http("/sandboxes/bot", token=token, port=port, want=404)
    for disk in ({}, {"diskMiB": 256}):
        http("/sandboxes/bot", {"cpus": 1, "memoryMiB": 512, **disk}, token, 409, port)
    assert not sql(env, "SELECT 1 FROM gov_loads")
    lock.communicate("COMMIT;", timeout=5)
    out, _ = proc.communicate(timeout=30)
    assert proc.returncode == 0
    receipt = json.loads(out)
    cid = receipt["containerId"]
    stack.callback(docker, "rm", "-fv", cid)
    assert http("/sandboxes/bot", token=token, port=port)["id"] == cid
    current = govern("configuration", agent="bot")
    assert current["appliedVersion"] == receipt["appliedVersion"] == receipt["installedVersion"] == 1
    assert receipt["loaded"] and receipt["valid"] and receipt["digest"] == current["digest"]
    state = ("inspect", "-f", "{{.Id}} {{.State.StartedAt}}", "zagent-bot")
    before = docker(*state)
    assert subprocess.run(cmd, env=host, capture_output=True).returncode != 0
    assert docker(*state) == before
    print("hidden through registration, appliedVersion=1, existing target unchanged")
    return host, govern, cid


if __name__ == "__main__":
    with ExitStack() as stack:
        run(stack)
