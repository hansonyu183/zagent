"""Run a fresh Freehand session against a sandbox-local scripted model."""

from contextlib import redirect_stdout
import json
import subprocess
import sys
from pathlib import Path

from tests.freehand.acceptance import configure, docker, turn, upload


def main(cid, expected):
    # The denial turn follows a successful read in the same running container.
    if expected not in ("denied", "online"):
        assert docker("exec", cid, "freehand", "--version") == "freehand 0.1.5"
        docker(
            "exec", cid, "sh", "-ec",
            "for i in $(seq 80); do grep -q @zagent-tool /proc/net/unix && exit 0; sleep .1; done; exit 1",
        )
        upload(cid, "/tmp/chat.py", Path("tests/frameworks/chat.py").read_text())
        upload(cid, "/tmp/model.py", Path("tests/oit/model.py").read_text())
    online = expected in ("online", "first")
    request = json.load(sys.stdin) if online else dict(action="call", module="sup", ledger="west",
                                                       tool="sup.v_ab.by-number", number="AB-1")
    with subprocess.Popen(
        ["docker", "exec", cid, "python", "-u", "/tmp/model.py", json.dumps(request)],
        stdout=subprocess.PIPE, text=True,
    ) as model:
        port = int(model.stdout.readline())
        configure(cid, "ab-probe", f"http://127.0.0.1:{port}/v1", False)
        with redirect_stdout(sys.stderr):
            result = turn(cid, {"message": "按请求调用 OIT 工具"})
        assert model.wait(timeout=5) == 0
    assert result["usage"]["model_calls"] == 2 and result["usage"]["tool_calls"] == 1
    payload, status = result["reply"].splitlines()
    if online:
        assert status.startswith("[exit 0," if json.loads(payload)["code"] == 200 else "[exit 1,")
        print(payload)
        return
    if expected == "denied":
        assert json.loads(payload) == {"code": 403, "data": {"state": "denied"}}
        assert status.startswith("[exit 1,")
    else:
        row = {
            "Source": {"Ledger": "west", "Operator": "worker"},
            "Number": "AB-1",
            "NativeAmount": expected,
        }
        assert json.loads(payload) == {"code": 200, "data": {"state": "ok", "rows": [row]}}
        assert status.startswith("[exit 0,")
    print("Freehand AB", "denied without rows" if expected == "denied" else "matched API and SQL")


if __name__ == "__main__":
    main(*sys.argv[1:])
