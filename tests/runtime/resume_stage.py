"""Interrupt a real staged update after commit, before independent readback."""
from contextlib import ExitStack
import json
from pathlib import Path
import subprocess

from tests.freehand.linked import sql
from tests.runtime.host import installed
from tests.scheduler.acceptance import wait
from tests.tools.acceptance import docker


def verify(stack):
    host, govern, cid, stop = installed(stack, "bot")
    docker("exec", cid, "touch", "/workspace/retained")
    govern("framework", agent="bot", framework="freehand", native={"max_output_tokens": 256}, expectedVersion=1)
    stop()
    command = [Path(host["PGHOST"]) / "first", "-agent", "bot", "-version", "2"]

    def lock(mode):
        proc = stack.enter_context(subprocess.Popen(
            ["psql", "-XqAt", "-v", "ON_ERROR_STOP=1"], env=host,
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True))
        stack.callback(proc.terminate)
        print(f"BEGIN; LOCK TABLE gov_loads IN {mode} MODE; SELECT 1;", file=proc.stdin, flush=True)
        return proc

    # Queue the read barrier behind the installation writer.
    writer = lock("SHARE")
    assert writer.stdout.readline().strip() == "1"
    update = stack.enter_context(subprocess.Popen([*command, "-update-stopped"], env=host, stdout=subprocess.PIPE))
    stack.callback(update.terminate)
    pending = "SELECT mode FROM pg_locks WHERE relation='gov_loads'::regclass AND NOT granted"
    wait(lambda: "RowExclusiveLock" in sql(host, pending))
    reader = lock("ACCESS EXCLUSIVE")
    wait(lambda: "AccessExclusiveLock" in sql(host, pending))
    writer.communicate("COMMIT;", timeout=5)
    wait(lambda: "AccessShareLock" in sql(host, pending))
    update.terminate()
    assert not update.communicate(timeout=5)[0] and update.returncode != 0
    reader.communicate("COMMIT;", timeout=5)

    receipt = """SELECT g.xmin::text FROM gov_loads g JOIN sandbox_installations i
        USING(agent,container_id,version,digest) WHERE agent='bot' AND version=2"""
    [original] = sql(host, receipt)
    state = ("inspect", "-f", "{{.Name}} {{.State.Status}}", cid)
    resume = [*command, "-resume-staged"]
    assert subprocess.run(resume, env=host, capture_output=True).returncode != 0
    assert docker(*state) == "/za-stage-bot running"
    docker("stop", "-t", "1", cid)
    assert docker(*state) == "/za-stage-bot exited"
    result = json.loads(subprocess.check_output(resume, env=host))
    assert result["containerId"] == cid and result["loaded"] and result["appliedVersion"] == 2
    assert docker(*state) == "/zagent-bot running"
    docker("exec", cid, "test", "-f", "/workspace/retained")
    [renewed] = sql(host, receipt)
    assert renewed != original and govern("configuration", agent="bot")["appliedVersion"] == 2
    assert subprocess.run(resume, env=host, capture_output=True).returncode != 0
    assert sql(host, receipt) == [renewed]
    print("committed stage resumed, fresh receipt, same workspace, running stage and public replay refused")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
