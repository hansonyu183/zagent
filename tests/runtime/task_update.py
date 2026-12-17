"""An installed Freehand task client crosses a governed configuration change."""
from contextlib import ExitStack
import json
from pathlib import Path
import subprocess

from tests.freehand.linked import sql
from tests.runtime.host import installed
from tests.scheduler.acceptance import client, wait
from tests.tools.acceptance import docker


def verify(stack):
    host, govern, cid, stop = installed(stack, "bot")
    root = Path(host["PGHOST"])
    govern("template", name="tasks", rules={"tool:scheduler": "allow"})
    govern("assign", scope="agent:bot", template="tasks")
    binary = root / "scheduler"
    subprocess.run(["go", "build", "-race", "-o", binary, "./cmd/zagent-scheduler"], check=True)
    log = root / "tasks.log"
    worker = stack.enter_context(subprocess.Popen(
        [binary, *client("update.sh")], env=host, stderr=stack.enter_context(log.open("w"))))
    stack.callback(worker.terminate)
    wait(lambda: sql(host, "SELECT to_regclass('scheduler_agents')") == ["scheduler_agents"])

    def control(**request):
        out = subprocess.check_output([binary, "-control", "bot"], env=host, input=json.dumps(request), text=True)
        assert json.loads(out)["code"] == 200

    control(action="configure", slots=2, lease=120)
    control(action="plan", plan="first", task="first")
    wait(lambda: docker("exec", cid, "sh", "-c", "test -s ledger && echo yes || :") == "yes")
    first = docker("exec", cid, "cat", "ledger")
    # Hold a copy of the exact admitted argv, including the host boot guard.
    [execution] = json.loads(docker("inspect", "-f", "{{json .ExecIDs}}", cid))
    config = json.loads(subprocess.check_output([
        "curl", "--noproxy", "*", "-fsS", "--unix-socket", host["ZAGENT_SOCKET"],
        f"http://docker/v1.45/exec/{execution}/json"]))["ProcessConfig"]
    govern("framework", agent="bot", framework="freehand", native={"max_output_tokens": 256}, expectedVersion=1)
    control(action="plan", plan="second", task="second")
    wait(lambda: sql(host, "SELECT state FROM scheduler_batches WHERE plan='second'") == ["queued"])
    docker("exec", cid, "touch", "retry")
    wait(lambda: sql(host, "SELECT progress FROM scheduler_batches WHERE plan='first'") == ["paused"])
    stop()
    failures = log.read_text().count("task client unavailable")
    wait(lambda: log.read_text().count("task client unavailable") > failures)
    assert docker("inspect", "-f", "{{.State.Status}}", cid) == "exited"
    before = sql(host, """SELECT id,state,attempt,operation_ref FROM scheduler_batches
        WHERE expires>clock_timestamp() OR state='queued' ORDER BY id""")
    second = before[1].split("|")[0]
    assert before == [f"{first}|running|1|entry-{first}", f"{second}|queued|0|"]
    update = [root / "first", "-update-stopped", "-agent", "bot", "-version", "2"]
    result = json.loads(subprocess.check_output(update, env=host))
    assert result["appliedVersion"] == 2 and result["containerId"] == cid
    delayed = subprocess.run(["docker", "-H", "unix://" + host["ZAGENT_SOCKET"], "exec", cid,
                              config["entrypoint"], *config["arguments"]], capture_output=True, timeout=5)
    assert delayed.returncode == 75 and not delayed.stdout
    wait(lambda: sql(host, "SELECT count(*) FROM scheduler_batches WHERE state='done'") == ["2"])
    assert sql(host, """SELECT id,attempt,operation_ref,evidence FROM scheduler_batches ORDER BY id""") == [
        f"{first}|2|entry-{first}|checked-{first}", f"{second}|1||ledger-{second}"]
    assert docker("exec", cid, "cat", "ledger").splitlines() == [first, second]
    assert worker.poll() is None
    print("pending claim blocked, stopped until update, original batch checked, second batch executed once")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
