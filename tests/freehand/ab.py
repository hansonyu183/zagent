"""Run only in the disposable integration tree containing B #69 at 4976360."""

import json
import os
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.acceptance import docker
from tests.freehand.firstsend import signer, source
from tests.freehand.inbox import fixture
from tests.freehand.linked import sql


def verify(stack):
    src = source()
    subprocess.run(
        ["go", "test", "-count=1", "-run", "^TestABVector$", "./adapters/freehand/firstsend"],
        env={**os.environ, "ZA40_AB_VECTOR": str(src / "internal/firstsend/testdata/ab-document-v1.json")},
        check=True,
    )
    root, env, box = fixture(stack)
    files, channel = signer(root, src, env)
    subprocess.run(["createdb", "inbox"], env=env, check=True)
    subprocess.run(
        ["go", "test", "-race", "-c", "-o", root / "receive", "tests/freehand/testdata/ab_test.go"],
        check=True,
    )
    # Attach a separate Receiver process to B's existing allow/deny checkpoints.
    # Keep the pinned test, its real grant setup and independent API/SQL probes intact.
    test = Path("internal/oit/reference_test.go").resolve()
    marker = "check := func(want bool) {"
    code = test.read_text()
    assert code.count(marker) == 1
    hook = """
        probe := exec.Command(os.Getenv("ZA40_RECEIVE"), "-test.v", "-test.timeout=40s")
        probe.Env = append(os.Environ(), "ZA40_ALLOW="+strconv.FormatBool(want))
        probe.Stdout,probe.Stderr=os.Stdout,os.Stderr
        must(t,probe.Run())
    """
    patched = root / "reference_test.go"
    patched.write_text(
        code.replace("import (", 'import ("os/exec";"strconv";', 1).replace(marker, marker + hook)
    )
    overlay = root / "probe.json"
    overlay.write_text(json.dumps({"Replace": {str(test): str(patched)}}))
    env.update(
        files,
        OIT_SRC=str(src),
        ZA40_RECEIVE=str(root / "receive"),
        ZA40_INBOX_BOX=box,
        PWD=str(Path.cwd()),
        GOFLAGS=f"-overlay={overlay}",
    )
    subprocess.run(["bash", "tests/oit/identity.sh", "reference"], env=env, check=True)
    inbox = dict(env, PGDATABASE="inbox")
    cols = "message_id,ab_number,fingerprint"
    rows = sql(inbox, f"SELECT {cols} FROM freehand_messages ORDER BY message_id")
    assert len(rows) == 2 and rows == sql(
        channel, f"SELECT {cols} FROM oit_channel.first_send ORDER BY message_id"
    )
    assert sql(inbox, "SELECT count(DISTINCT native_session),count(reply) FROM freehand_messages") == ["1|2"]
    assert "AB-1" in docker("exec", box, "cat", "/tmp/request")
    print("AB and follow-up matched upstream, two replies in one native session")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
