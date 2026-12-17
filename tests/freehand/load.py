"""Verify host validation, independent native loading and content-stable session revisions."""

import json
import subprocess
import sys
from contextlib import ExitStack

from tests.freehand.acceptance import RUN, docker, turn, upload
from tests.freehand.configuration import offline_sandbox

SNAPSHOT = {
    "model": "probe",
    "gateway": "https://gateway.test/v1",
    "enterprise": "企业",
    "department": "部门",
    "agent": "agent-test",
    "native": {
        "hooks": {"pre_bash": ["false"]},
        "mcp_servers": {"test": {"command": "false", "args": []}},
        "max_output_tokens": 256,
        "bash_timeout_s": 30,
        "reasoning_effort": "low",
    },
}
DIGEST = "75e3293df7298126c0cd1db45a810d8eea5ab1a537fd5281444250f54bb6bb92"
PATH = "/etc/zagent-freehand.json"
FAILED = {"type": "configuration", "valid": False, "loaded": False}


def receipt(cmd, raw=None, expected=0):
    p = subprocess.run(cmd, check=False, input=raw, text=True, capture_output=True, timeout=15)
    assert p.returncode == expected and not p.stderr
    return json.loads(p.stdout)


def host():
    cmd = [sys.executable, "-I", "adapters/freehand/runtime.py", "--validate", "probe", SNAPSHOT["gateway"]]
    raw = json.dumps(SNAPSHOT)
    assert receipt(cmd, raw) == {"type": "configuration", "valid": True, "loaded": False, "digest": DIGEST}
    assert receipt(cmd, '{"model":"hidden",' + raw[1:], 1) == FAILED
    for patch in [
        {"version": 2},
        {"model": "other"},
        {"gateway": "https://other.test/v1"},
        {"department": None},
        {"agent": "x" * 40000},
        {"native": {"max_output_tokens": True}},
        {"native": {"bash_timeout_s": 0}},
        {"native": {"reasoning_effort": "unknown"}},
        {"native": {"hooks": {"pre_bash": "false"}}},
        {"native": {"mcp_servers": {"test": {"command": "false", "env": {"KEY": "canary"}}}}},
    ]:
        assert receipt(cmd, json.dumps(SNAPSHOT | patch), 1) == FAILED
    for url in [
        "https://key@gateway.test/v1",
        "https://gateway.test/v1?key=canary",
        "http://gateway.test/v1",
    ]:
        assert receipt([*cmd[:-1], url], json.dumps(SNAPSHOT | {"gateway": url}), 1) == FAILED
    print("host validation and digest verified")


def verify(stack):
    name = offline_sandbox(stack, "za40:load")
    load = ["docker", "exec", name, *RUN, "--load"]
    upload(name, PATH, json.dumps(SNAPSHOT, ensure_ascii=False, sort_keys=True))
    result = receipt(load)
    assert result == {
        "type": "configuration",
        "valid": True,
        "loaded": True,
        "frameworkVersion": "0.1.5",
        "model": "probe",
        "digest": DIGEST,
    }
    print(result)
    # A valid installed snapshot alone cannot attest that Freehand consumed the instructions.
    docker("exec", name, "ln", "-sf", "/dev/null", ".freehand/AGENTS.md")
    assert receipt(load, expected=1) == FAILED
    docker("exec", name, "rm", ".freehand/AGENTS.md")

    local = SNAPSHOT | {"gateway": "http://127.0.0.1:8080/v1"}
    upload(name, PATH, json.dumps(local))
    run = ["python", "/tmp/capture.py", *RUN]
    sid = turn(name, {"message": "first"}, run=run)["session"]
    upload(name, PATH, json.dumps(local, sort_keys=True, indent=2, ensure_ascii=False))
    current = receipt(load)
    assert current["digest"] != DIGEST
    assert current["digest"] == docker("exec", name, "cat", ".freehand/sessions/" + sid + "/revision")
    assert turn(name, {"message": "again", "session": sid}, run=run)["session"] == sid
    print("native mismatch rejected and identical content resumed")


if __name__ == "__main__":
    host()
    with ExitStack() as stack:
        verify(stack)
