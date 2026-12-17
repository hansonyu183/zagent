"""Two empty 256 MiB volumes and the #123 loopback image on a disposable engine."""
import json
import os
import secrets
import shutil
import subprocess
from contextlib import ExitStack

from tests.freehand.linked import AGENTS, bind, sql
from tests.freehand.quota import governance, management
from tests.rpc.acceptance import shell_fixture
from tests.rpc.collaboration import calls_log
from tests.tools.acceptance import docker


def processes(cid):
    return set(docker("top", cid, "-eo", "pid,comm").splitlines()[1:])


def build_driver(root):
    # Only the driver needs the unmerged task package. Keep production binaries on HEAD.
    src = root / "driver-src"
    src.mkdir()
    for revision in (["HEAD"], ["5f80bd3f1d96edd01e40ef306f7166a3096a70d6", "internal/collaboration"]):
        archive = subprocess.check_output(["git", "archive", *revision])
        subprocess.run(["tar", "-xf", "-"], input=archive, cwd=src, check=True)
    shutil.copy(src / "tests/recovery/testdata/task.go", src / "internal/scheduler")
    shutil.copy(src / "tests/oit/testdata/inflight.go", src / "internal/organization/inflight_test.go")
    subprocess.run(["go", "test", "-race", "-tags", "collaboration", "-c", "-o", root / "driver",
                    "./internal/organization"], cwd=src, check=True)


def verify(stack):
    assert not docker("ps", "-aq")
    image = docker("image", "inspect", "-f", "{{.Id}}", "za49:host-codex")
    settings = dict(ZAGENT_SOCKET=os.environ["ZAGENT_SOCKET"], ZAGENT_RPC_GATEWAY="https://gateway.test/v1",
                    ZAGENT_IMAGE=image, ZAGENT_CODEX_IMAGE=image)
    root, env = management(stack, directory=None, **settings)
    govern = governance(root, env)
    host = {**settings, **{k: env[k] for k in ("PATH", "PGUSER", "PGDATABASE", "PGHOST")}}
    subprocess.run(["go", "build", "-o", root / "first", "./cmd/zagent-first-install"], check=True)
    build_driver(root)
    oit = os.environ["OIT_SRC"]
    assert subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=oit, text=True).strip() == (
        "505ba02552592f23a21960ee8c9caae500086947")
    assert not subprocess.check_output(["git", "--no-optional-locks", "status", "--porcelain"], cwd=oit)
    bind(stack, root, env, govern)
    govern("key", id="local", account="test", provider="script", secret=secrets.token_hex(16))
    govern("template", name="events", rules={"tool:scheduler": "allow"})
    govern("assign", scope="enterprise", template="events")
    shell_fixture(govern, AGENTS)
    targets = {}
    for agent in AGENTS:
        govern("model", agent=agent, key="local", model="probe", rate=2)
        govern("framework", agent=agent, framework="codex", native={}, expectedVersion=0)
        receipt = json.loads(subprocess.check_output(
            [root / "first", "-agent", agent, "-version", "1", "-disk", "256"], env=host))
        cid = targets[agent] = receipt["containerId"]
        stack.callback(docker, "rm", "-fv", cid)
        assert docker("inspect", "-f", "{{.HostConfig.NetworkMode}}", cid) == "none"

    before = {a: processes(cid) for a, cid in targets.items()}
    tasks = """SELECT t.agent,t.id,b.id,b.occurrence FROM collaboration_tasks t
        JOIN scheduler_batches b ON b.collaboration_id=t.id AND b.id=t.batch_id AND b.agent=t.agent
        WHERE t.owner=t.agent AND NOT t.paused AND b.state='running' AND b.attempt=1
        AND b.operation_ref=t.id::text AND b.evidence='' AND b.progress='' ORDER BY b.id"""
    with subprocess.Popen([root / "driver", "-test.run=^TestInFlightDeparture$", "-test.timeout=60s"], env=host,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as proc:
        line = proc.stdout.readline().strip()
        assert line == "running", line
        for agent, cid in targets.items():
            docker("exec", cid, "sh", "-ec",
                   "for i in $(seq 100); do test ! -s running || exit 0; sleep .1; done; exit 1")
            assert {"python", "codex", "sleep"} <= {p.split()[1] for p in processes(cid) - before[agent]}
        links = sql(host, tasks)
        assert len(links) == 3
        output, _ = proc.communicate("depart\n")
        assert proc.returncode == 0, output
    assert sql(host, tasks) == links
    assert sql(host, """SELECT a.id,a.enabled,b.state FROM gov_agents a JOIN oit_bindings b ON b.agent=a.id
                        WHERE a.id IN ('alice','bot') ORDER BY a.id""") == ["alice|f|disabled", "bot|f|active"]
    assert sql(host, """SELECT agent,action FROM org_events WHERE operator='worker' ORDER BY id""") == [
        "alice|disable-binding", "alice|handover", "bot|owner-left"]
    for agent, cid in targets.items():
        assert processes(cid) == before[agent]
        docker("exec", cid, "sh", "-ec", "test -s running && test ! -e late")
        expected = ["held work ping"] if agent == "alice" else []
        assert calls_log(cid).splitlines() == expected + [agent + " work interrupt"]
    print("two native stops, no return, three original checkpoints retained, handover and owner-left recorded")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
