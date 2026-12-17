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


def prepare(stack, agent, framework=None, *, presence=None):
    if framework is None:
        framework = os.getenv("ZA49_TEST_FRAMEWORK", "freehand")
    assert framework in ("freehand", "codex", "pi")
    assert not docker("ps", "-aq")
    settings = {k: os.environ[k] for k in ("ZAGENT_SOCKET", "ZAGENT_IMAGE")}
    if framework == "freehand":
        settings["ZAGENT_FREEHAND_GATEWAY"] = "https://gateway.test/v1"
    else:
        settings["ZAGENT_RPC_GATEWAY"] = "https://gateway.test/v1"
        settings["ZAGENT_" + framework.upper() + "_IMAGE"] = settings["ZAGENT_IMAGE"]
    options = dict(settings)
    if presence:
        options["ZAGENT_PRESENCE_SOCKET"], options["ZAGENT_PRESENCE_PUBLIC_KEY"] = presence
    root, env = management(stack, directory=None, OIT_URL=OIT, **options)
    govern = governance(root, env)
    bind(stack, root, env, govern)
    govern("key", id="local", account="test", provider="script", secret=secrets.token_hex(16))
    govern("model", agent=agent, key="local", model="probe", rate=2)
    if framework != "freehand":
        from tests.rpc.acceptance import shell_fixture
        shell_fixture(govern, [agent])
    govern("framework", agent=agent, framework=framework, native={}, expectedVersion=0)
    desired = govern("configuration", agent=agent)
    assert desired["framework"] == framework
    assert desired["desiredVersion"] == 1 and not desired.get("appliedVersion")
    subprocess.run(["go", "build", "-o", root / "first", "./cmd/zagent-first-install"], check=True)
    host = {**settings, **{k: env[k] for k in ("PATH", "PGUSER", "PGDATABASE", "PGHOST")}}
    cmd = [root / "first", "-agent", agent, "-disk", "256", "-version", "1"]

    assert not sql(env, "SELECT 1 FROM sandbox_schedule")
    return host, env, govern, cmd


def run(stack, agent="bot"):
    host, env, govern, cmd = prepare(stack, agent)
    port = env["ZAGENT_PORT"]
    token = http("/sessions", {"operator": "admin", "password": env["ZAGENT_PASSWORD"]}, port=port)["token"]
    path = "/sandboxes/" + agent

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
    assert docker("inspect", "-f", "{{.State.Running}}", "za-stage-" + agent) == "true"
    http(path, token=token, port=port, want=404)
    for disk in ({}, {"diskMiB": 256}):
        http(path, {"cpus": 1, "memoryMiB": 512, **disk}, token, 409, port)
    assert not sql(env, "SELECT 1 FROM gov_loads")
    lock.communicate("COMMIT;", timeout=5)
    out, _ = proc.communicate(timeout=30)
    assert proc.returncode == 0
    receipt = json.loads(out)
    cid = receipt["containerId"]
    stack.callback(docker, "rm", "-fv", cid)
    assert http(path, token=token, port=port)["id"] == cid
    assert receipt["agentId"] == agent
    assert sql(env, "SELECT agent FROM sandbox_schedule WHERE active") == [agent]
    current = govern("configuration", agent=agent)
    assert current["appliedVersion"] == receipt["appliedVersion"] == receipt["installedVersion"] == 1
    assert receipt["loaded"] and receipt["valid"] and receipt["digest"] == current["digest"]
    state = ("inspect", "-f", "{{.Id}} {{.State.StartedAt}}", "zagent-" + agent)
    before = docker(*state)
    assert subprocess.run(cmd, env=host, capture_output=True).returncode != 0
    assert docker(*state) == before
    print(agent, "hidden through registration, appliedVersion=1, existing target unchanged")
    return host, govern, cid


if __name__ == "__main__":
    with ExitStack() as stack:
        run(stack)
