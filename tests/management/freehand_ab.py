"""Run from the repository root with a dedicated engine and synthetic PostgreSQL."""

import json
import os
import subprocess
import sys
import tempfile
from pathlib import Path

from tests.freehand.acceptance import configure, docker, turn, upload
from tests.freehand.linked import sql


def verify():
    assert os.environ["PGHOST"] == "127.0.0.1" and os.environ["PGPORT"]
    assert not docker("-H", "unix://" + os.environ["ZA43_SOCKET"], "ps", "-aq")
    with tempfile.TemporaryDirectory(dir="/tmp") as folder:
        root = Path(folder).resolve()
        src = root / "oit"
        subprocess.run(["git", "clone", "-q", "--shared", "-n", os.getenv("OIT_SRC", "../oit-go"), src], check=True)
        subprocess.run(["git", "checkout", "-q", "--detach", "ea08acba9e6d05593c5d36a7763633fa7bd57b17"], cwd=src, check=True)
        # Keep B's sandbox setup, real grant, API/SQL baseline and role withdrawal.
        test = Path("internal/oit/sandbox_test.go").resolve()
        code = test.read_text()
        anchor = '"tests.oit.freehand"'
        assert code.count(anchor) == 1 and code.count('turn("denied")') == 1
        code = code.replace(anchor, '"tests.management.freehand_ab"').replace(
            'turn("denied")', 'oittest.ReceiptRefusal(t, b.Ledger, 403)\nturn("revoked")')
        patched = root / test.name
        patched.write_text(code)
        overlay = root / "overlay.json"
        overlay.write_text(json.dumps({"Replace": {str(test): str(patched)}}))
        subprocess.run(["go", "test", "-c", "-o", root / "steps", "tests/management/testdata/ab_steps_test.go"], check=True)
        env = dict(os.environ, ZA46_STEPS=str(root / "steps"), OIT_SRC=str(src), GOFLAGS=f"-tags=oit_wait -overlay={overlay}",
                   ZAGENT_CONFIRM_SOCKET=str(root / "confirm.sock"))
        subprocess.run(["tests/oit/identity.sh", "freehand"], env=env, check=True)


def setup(cid):
    docker("exec", cid, "sh", "-ec", "for i in $(seq 80); do grep -q @zagent-tool /proc/net/unix && exit 0; sleep .1; done; exit 1")
    upload(cid, "/tmp/chat.py", Path("tests/frameworks/chat.py").read_text())
    # Reuse the actual AB bash command and the scripted gateway's verbatim echo.
    model = Path("tests/oit/model.py").read_text().replace('"ab-probe"', '"probe"')
    model = model.replace('command = """echo', 'command = """python extension.py script && freehand mcp call lab-mcp probe >/dev/null && echo')
    upload(cid, "/tmp/model.py", model)
    extension = Path("tests/freehand/extension.py").read_text()
    start, end = extension.index("def check("), extension.index('if sys.argv[1] == "child"')
    check = Path("tests/management/testdata/ab_check.py").read_text()
    upload(cid, "/workspace/extension.py", extension[:start] + check + "\n\n" + extension[end:])


def exercise(cid, expected):
    docker("exec", cid, "sh", "-c", ": > calls")
    with subprocess.Popen(["docker", "exec", cid, "python", "-u", "/tmp/model.py"],
                          stdout=subprocess.PIPE, text=True) as model:
        port = int(model.stdout.readline())
        configure(cid, "probe", f"http://127.0.0.1:{port}/v1", False)
        result = turn(cid, {"message": "查 west 账套 AB-1 收货单"})
        assert model.wait(timeout=5) == 0
    assert result["usage"]["tool_calls"] == 1 and result["usage"]["model_calls"] == 2
    payload, status = result["reply"].splitlines()
    calls = [json.loads(line) for line in docker("exec", cid, "cat", "calls").splitlines()]
    assert [source for source, _, _ in calls] == ["hook", "script", "mcp"]
    if expected == "confirm":
        want = {"code": 503, "data": {"state": "confirm"}}
    elif expected in ("deny", "revoked"):
        want = {"code": 403, "data": {"state": "denied"}}
    else:
        row = {"Source": {"Ledger": "west", "Operator": "worker"}, "Number": "AB-1", "NativeAmount": expected}
        want = {"code": 200, "data": {"state": "ok", "rows": [row]}}
    exit_code = int(want["code"] != 200)
    assert json.loads(payload) == want and status.startswith(f"[exit {exit_code},")
    assert all(code == exit_code and reply == want for _, code, reply in calls)
    print("Freehand, pre_bash, script, MCP", expected, want["code"], want["data"]["state"], flush=True)


if __name__ == "__main__":
    if len(sys.argv) == 1:
        verify()
    else:
        cid, expected = sys.argv[1:]

        def step(decision=""):
            subprocess.run([os.environ["ZA46_STEPS"], "-test.v"], env=dict(os.environ, ZA46_STEP=decision), check=True)

        if expected == "revoked":
            ledger = dict(os.environ, PGDATABASE=os.environ["ZA39_DATABASE"] + "_west")
            assert sql(ledger, "SELECT actions FROM isolated.mup_role_priv WHERE priv_obj_id='v_ab'") == [""]
            # Restore only the fixture's initial platform policy after source revocation.
            step("allow")
            exercise(cid, expected)
        else:
            setup(cid)
            exercise(cid, expected)
            for decision in ("confirm", "deny"):
                step(decision)
                exercise(cid, decision)
        step()
