"""Observe real adapter exits and remaining processes on a dedicated Docker engine."""

import json
import select
import subprocess
import time
from contextlib import ExitStack

from tests.freehand.acceptance import RUN as FREEHAND
from tests.freehand.acceptance import docker, upload
from tests.freehand.configuration import offline_sandbox
from tests.freehand.load import FAILED, receipt
from tests.freehand.quota import setup
from tests.rpc.acceptance import RUN as RPC
from tests.rpc.acceptance import shell_fixture

TOOL = f"""
import os, subprocess, sys, time
from pathlib import Path

if sys.argv[1] == "worker":
    for _ in range(150):
        if Path("/tmp/load").exists():
            break
        time.sleep(.1)
    else:
        sys.exit(1)
    output = subprocess.check_output({FREEHAND + ["--load"]!r}, timeout=8)
    Path("/tmp/local").write_bytes(output)
    os.execlp("sleep", "sleep", "46")

subprocess.run(sys.argv[1:], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, check=True, timeout=20)
assert b"nested-marker" in Path("/tmp/request").read_bytes()
worker = [sys.executable, __file__, "worker"] if sys.argv[1] == "freehand" else ["sleep", "46"]
subprocess.Popen(worker, start_new_session=True, stdin=subprocess.DEVNULL,
                 stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
os.execlp("sleep", "sleep", "45")
"""

NESTED = {
    "freehand": "freehand --json -p nested-marker",
    "pi": "pi --offline --no-tools --no-extensions --no-mcp --model assigned/gpt-5.4 -p nested-marker",
    "codex": 'codex exec --skip-git-repo-check --sandbox read-only -c model_provider="assigned" -m gpt-5.4 nested-marker',
}


def processes(cid):
    rows = docker("top", cid, "-eo", "pid,stat,args").splitlines()[1:]
    live = {}
    for row in rows:
        pid, state, args = row.split(None, 2)
        if not state.startswith("Z"):
            live[pid] = args
    return live


def wait_file(cid, path):
    docker(
        "exec",
        cid,
        "sh",
        "-ec",
        'for i in $(seq 100); do test ! -f "$1" || exit 0; sleep .1; done; exit 1',
        "sh",
        path,
    )


def verify(stack, framework, case, shell):
    cid = offline_sandbox(stack, "za40:drain-" + framework)
    config = {
        "enterprise": "test",
        "department": "",
        "agent": "lab",
        "model": "gpt-5.4",
        "gateway": "http://127.0.0.1:8080/v1",
    }
    if framework == "freehand":
        run = FREEHAND
        path = "/etc/zagent-freehand.json"
        lock = ".freehand/runtime.lock"
    else:
        run = RPC
        config["shell"] = shell
        path = "/etc/zagent-runtime.json"
        lock = ".runtime.lock"
    upload(cid, path, json.dumps(config))
    command = "sleep 45"
    if case == "nested":
        upload(cid, "/tmp/tool.py", TOOL)
        command = "python /tmp/tool.py " + NESTED[framework]
    docker("exec", "-d", cid, "python", "/tmp/capture.py", "--tool", command)
    wait_file(cid, "/tmp/ready")
    baseline = processes(cid)

    proc = stack.enter_context(
        subprocess.Popen(
            ["docker", "exec", "-i", cid, *run],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            text=True,
        )
    )
    stack.callback(proc.kill)
    proc.stdin.write('{"message":"drain-probe"}\n')
    proc.stdin.close()
    assert select.select([proc.stdout], [], [], 15)[0]
    session = json.loads(proc.stdout.readline())
    assert session["type"] == "session"
    deadline = time.monotonic() + 25
    while True:
        if "sleep 45" in processes(cid).values():
            break
        if proc.poll() is not None or time.monotonic() > deadline:
            raise AssertionError("tool not running")
        time.sleep(0.15)
    if framework == "freehand":
        load = ["docker", "exec", cid, *FREEHAND, "--load"]
        assert receipt(load, expected=1) == FAILED
    kill = case == "kill"
    docker("exec", cid, "sh", "-c", 'kill -"$1" "$2"', "sh", "KILL" if kill else "INT", str(session["pid"]))
    status = proc.wait(timeout=12)
    events = [json.loads(line)["type"] for line in proc.stdout]
    assert "tool_start" in events
    if kill:
        assert status == 137
    else:
        assert status == 130 and events[-1] == "cancelled"
    docker("exec", cid, "flock", "-n", lock, "true")
    if framework == "freehand":
        trusted = receipt(load)
        assert trusted["valid"] and trusted["loaded"] and trusted["model"] == config["model"]
        if case == "nested":
            docker("exec", cid, "touch", "/tmp/load")
            wait_file(cid, "/tmp/local")
            assert json.loads(docker("exec", cid, "cat", "/tmp/local")) == trusted
    time.sleep(0.5)
    remaining = [args for pid, args in processes(cid).items() if pid not in baseline]
    print(
        framework,
        case,
        status,
        "live beyond baseline",
        len(remaining),
        "foreground",
        "sleep 45" in remaining,
        "worker",
        "sleep 46" in remaining,
        flush=True,
    )
    if case == "nested":
        assert "sleep 46" in remaining
    elif kill and framework == "freehand":
        assert "sleep 45" in remaining and any("/bin/freehand " in a for a in remaining)
    elif not kill:
        assert not remaining
    docker("stop", "-t", "1", cid)
    assert docker("inspect", "-f", "{{.State.Running}} {{.State.Pid}}", cid) == "false 0"


if __name__ == "__main__":
    with ExitStack() as env:
        govern, *_ = setup(env, "gpt-5.4", "test")
        shell_fixture(govern, ["lab"])
        shell = govern("check", agent="lab", resource="operation:shell:call")["decision"]
        for framework in NESTED:
            for case in ("cancel", "kill", "nested"):
                with ExitStack() as stack:
                    verify(stack, framework, case, shell)
