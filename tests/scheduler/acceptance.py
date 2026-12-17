"""Only for a disposable Docker engine and a local test PostgreSQL cluster."""
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tempfile
import time
from urllib.error import URLError

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "tools"))
from acceptance import command, docker, http


def wait(check, timeout=15):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        try:
            if check():
                return
        except URLError:
            pass
        time.sleep(.1)
    raise AssertionError("timed out")


def sql(query):
    return command("psql", "-XAt", "-v", "ON_ERROR_STOP=1", "-c", query)


def client(script):
    directory = Path(__file__).parent
    return ["sh", "-ec", (directory / "rpc.sh").read_text() + (directory / script).read_text()]


def run(tmp, processes, owned):
    password = secrets.token_hex(32)
    os.environ.update(ZAGENT_PASSWORD=password, ZAGENT_PORT="18838")
    command("go", "build", "-o", str(tmp) + "/", "./cmd/zagent", "./cmd/zagent-scheduler")
    processes.append(subprocess.Popen([tmp / "zagent"]))
    wait(lambda: http("/status", want=401) is None)
    token = http("/sessions", {"operator": "admin", "password": password})["token"]

    def govern(action, **data):
        http("/governance/" + action, data, token)

    govern("create", kind="user", id="owner")
    govern("create", kind="dedicated", id="clock", owner="owner", department="it")
    govern("activate", agent="clock", enabled=True)
    govern("template", name="schedule", rules={"tool:scheduler": "allow"})
    govern("assign", scope="agent:clock", template="schedule")
    http("/sandboxes/clock", {"cpus": 1, "memoryMiB": 128}, token, 201)
    cid = http("/sandboxes/clock", token=token)["id"]
    owned.append(cid)

    def start():
        proc = subprocess.Popen([tmp / "zagent-scheduler", *client("agent.sh")])
        processes.append(proc)
        wait(lambda: sql("select to_regclass('scheduler_agents')") == "scheduler_agents")
        return proc

    def control(**q):
        result = subprocess.check_output([tmp / "zagent-scheduler", "-control", "clock"],
                                         input=json.dumps(q), text=True)
        assert json.loads(result)["code"] == 200, result

    proc = start()
    control(action="configure", lease=3)
    control(action="plan", plan="watch", text="每8秒 核对合成记录")
    wait(lambda: docker("inspect", "-f", "{{.State.Status}}", cid) == "running")
    assert sql("select state from scheduler_batches") == "queued"
    docker("exec", cid, "touch", "ready")
    wait(lambda: docker("exec", cid, "sh", "-c", "test -s ledger && echo yes || :") == "yes")
    proc.kill()
    proc.wait()
    docker("kill", cid)
    assert sql("select state||':'||operation_ref from scheduler_batches") == "running:entry-1"
    print("cold wake, no claim before readiness, receipt lost after commit", flush=True)
    wait(lambda: sql("select now() >= next_at + interval '16 seconds' from scheduler_plans") == "t", 27)
    start()
    wait(lambda: sql("select count(*) from scheduler_batches") == "4")
    wait(lambda: sql("select count(*) from scheduler_batches where state='done'") == "4", 7)
    control(action="cancel", plan="watch")
    rows = sql("select id,attempt,evidence from scheduler_batches order by id")
    assert rows.splitlines() == ["1|2|ledger-1", "2|1|ack-2", "3|1|ack-3", "4|1|ack-4"], rows
    assert docker("exec", cid, "cat", "ledger").splitlines() == ["1", "2", "3", "4"]
    print("restart: three distinct catch-ups, original verified without resubmit", rows)


if __name__ == "__main__":
    assert not docker("ps", "-aq", "--filter", "label=com.zagent.agent")
    db = "sched_" + secrets.token_hex(6)
    command("createdb", db)
    os.environ["PGDATABASE"] = db
    processes, owned = [], []
    try:
        with tempfile.TemporaryDirectory() as tmp:
            run(Path(tmp), processes, owned)
    finally:
        for proc in reversed(processes):
            if proc.poll() is None:
                proc.terminate()
                proc.wait(timeout=15)
        if owned:
            docker("rm", "-fv", *owned)
        command("dropdb", db)
