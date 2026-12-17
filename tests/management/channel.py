"""Run from the repository root with the disposable host image and empty alice volume."""

import json
import os
import subprocess
import tempfile
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.linked import sql
from tests.runtime.first_install import prepare
from tests.tools.acceptance import docker

REV = "a3693f011fc3feaf6fbbdce72f756dbafdf294d8"


def build(stack, scenario, revision=REV):
    root = Path(stack.enter_context(tempfile.TemporaryDirectory(dir="/tmp"))).resolve()
    src = root / "oit-go"
    subprocess.run(["git", "clone", "-q", "--shared", "-n", os.getenv("OIT_SRC", "../oit-go"), src], check=True)
    subprocess.run(["git", "checkout", "-q", "--detach", revision], cwd=src, check=True)
    api = src / "cmd/oit/httpapi"
    router = api / "router.go"
    anchor = "session := h.routes(deps)"
    text = router.read_text()
    assert text.count(anchor) == 1
    hook = 'exercisePayables(deps, handlers["trial"])' if scenario == "payables" else "exerciseChannel(deps, session)"
    (root / "router.go").write_text(text.replace(anchor, anchor + "\n\t" + hook))
    overlay = root / "overlay.json"
    data = Path(__file__).resolve().parent / "testdata"
    files = {
        str(router): str(root / "router.go"),
        str(api / "employee_login.go"): str(data / "channel_login.go"),
        str(api / "scenario_fixture.go"): str(data / f"channel_{scenario}.go"),
    }
    if scenario != "hot":
        files[str(api / "channel_fixture.go")] = str(data / "channel.go")
    if scenario == "ab":
        files[str(data / "dispatch/ab.go")] = str(data / "ab_reference.go")
    if scenario == "payables":
        files[str(data / "dispatch/payables.go")] = str(data / "payable_reference.go")
    overlay.write_text(json.dumps({"Replace": files}))
    work = root / "go.work"
    subprocess.run(["go", "work", "init", Path.cwd(), src], cwd=root, check=True)
    subprocess.run(
        ["go", "build", "-race", f"-overlay={overlay}", "-o", root / "dispatch", "./cmd/oit"],
        env=dict(os.environ, GOWORK=str(work)), cwd=src, check=True,
    )
    return root, src


def install(stack, src, host, govern, cmd, *, cold=True):
    receipt = json.loads(subprocess.check_output(cmd, env=host))
    cid = receipt["containerId"]
    stack.callback(docker, "rm", "-fv", cid)
    current = govern("configuration", agent="alice")
    assert current["appliedVersion"] == receipt["installedVersion"] == 1
    assert receipt["loaded"] and receipt["valid"] and current["digest"] == receipt["digest"]
    for name in ("channel", "inbox"):
        subprocess.run(["createdb", name], env=host, check=True)
    channel = dict(host, PGDATABASE="channel")
    subprocess.run(["psql", "-Xq", "-v", "ON_ERROR_STOP=1", "-f", src / "internal/firstsend/schema.sql"],
                   env=channel, check=True)
    if cold:
        docker("stop", "-t", "1", cid)
        assert docker("inspect", "-f", "{{.HostConfig.NetworkMode}} {{.State.Status}}", cid) == "none exited"
    return channel


def verify(stack):
    root, src = build(stack, "text")
    os.environ["OIT_SRC"] = str(src)
    host, _, govern, cmd = prepare(stack, "alice")
    channel = install(stack, src, host, govern, cmd)
    subprocess.run([root / "dispatch", "-config", Path(host["PGHOST"]) / "config"], env=host, timeout=90, check=True)
    inbox = dict(host, PGDATABASE="inbox")
    sent = sql(channel, """SELECT ledger,operator_id,message_id,conversation_id,fingerprint
        FROM oit_channel.first_send WHERE attempted AND ab_number IS NULL ORDER BY message_id""")
    got = sql(inbox, """SELECT ledger,operator_id,message_id,conversation,fingerprint
        FROM freehand_messages WHERE agent='alice' AND reply IS NOT NULL ORDER BY message_id""")
    assert len(sent) == 2 and sent == got
    assert sql(inbox, "SELECT count(*),count(DISTINCT native_session) FROM freehand_messages") == ["2|1"]
    print(REV, "cold + hot, two matching replies, one native session, retries read only")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
