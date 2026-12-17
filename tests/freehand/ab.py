"""Exercise the signed Receiver against the isolated #69 source service."""

import argparse
import json
import os
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.acceptance import docker
from tests.freehand.firstsend import signer, source
from tests.freehand.inbox import fixture
from tests.freehand.linked import sql


def verify(stack, history):
    src = source()
    if not history:
        subprocess.run(
            ["go", "test", "-count=1", "-run", "^TestReferenceVectors$", "./adapters/freehand/firstsend"],
            env={**os.environ, "ZA40_VECTORS": str(src / "internal/firstsend/testdata")},
            check=True,
        )
    root, env, box = fixture(stack)
    env["ZA40_INBOX_BOX"] = box
    if history:
        env["ZA44_HISTORY"] = "1"
    exercise(src, root, env)
    if history:
        inputs = docker("exec", box, "cat", "/tmp/inputs").splitlines()
        assert len(inputs) == 5
        marks = ("AB-1", "AB-2", "violet-original", "green-original", "mixed-purple")
        assert [[m for m in marks if m in line] for line in inputs] == [
            ["AB-2"],
            ["AB-1"],
            ["violet-original", "green-original"],
            ["mixed-purple"],
            ["green-original"],
        ]
        print("AB-1 and held mixed summary blocked, AB-2 alone reached the next inference")
        return
    request = docker("exec", box, "cat", "/tmp/request")
    assert request.index("AB-2") < request.index("AB-1")


def exercise(src, root, env):
    files, channel = signer(root, src, env)
    subprocess.run(["createdb", "inbox"], env=env, check=True)
    subprocess.run(
        [
            "go",
            "test",
            "-race",
            "-c",
            "-o",
            root / "receive",
            "tests/freehand/testdata/ab_test.go",
            "tests/freehand/testdata/history_ab_test.go",
        ],
        check=True,
    )
    # Attach a separate Receiver process to B's existing allow/deny checkpoints.
    # Keep the pinned test, its real grant setup and independent API/SQL probes intact.
    test = Path("internal/oit/reference_test.go").resolve()
    marker = "check := func(want bool) {"
    code = test.read_text()
    assert code.count(marker) == 1
    # The existing restriction keeps the manager's AB-2 visible and hides AB-1.
    setup = """
        _, err = ledger.Exec(ctx, `INSERT INTO isolated.ebs_v VALUES (4,'AB-2','AB','20260102','A','manager');
            INSERT INTO isolated.ebs_vr VALUES (4,'S1','W','CNY',15)`)
        must(t,err)
        stage := 0
    """
    hook = """
        stage++
        probe := exec.Command(os.Getenv("ZA40_RECEIVE"), "-test.v", "-test.timeout=40s")
        probe.Env = append(os.Environ(), "ZA40_ALLOW="+strconv.FormatBool(want), "ZA40_PARTIAL="+strconv.FormatBool(stage==4))
        probe.Stdout,probe.Stderr=os.Stdout,os.Stderr
        must(t,probe.Run())
    """
    imports = '"os/exec";"strconv";'
    history = env.get("ZA44_HISTORY") == "1"
    if history:
        imports = '"os/exec";"fmt";'
        setup += "var resume func()\n"
        hook = """
            stage++
            if stage == 3 {
                probe := exec.CommandContext(t.Context(), os.Getenv("ZA40_RECEIVE"), "-test.timeout=60s")
                probe.Stderr = os.Stderr
                out, err := probe.StdoutPipe()
                must(t,err)
                in, err := probe.StdinPipe()
                must(t,err)
                must(t,probe.Start())
                var phase string
                _, err = fmt.Fscanln(out,&phase)
                must(t,err)
                if phase != "held" { t.Fatal("missing held copies",phase) }
                resume = func() {
                    _, err := fmt.Fprintln(in,"restricted")
                    must(t,err)
                    must(t,probe.Wait())
                }
            }
            if stage == 4 { resume() }
        """
    patched = root / "reference_test.go"
    patched.write_text(code.replace("import (", "import (" + imports, 1).replace(marker, setup + marker + hook))
    overlay = root / "probe.json"
    overlay.write_text(json.dumps({"Replace": {str(test): str(patched)}}))
    env.update(
        files,
        OIT_SRC=str(src),
        ZA40_RECEIVE=str(root / "receive"),
        PWD=str(Path.cwd()),
        GOFLAGS=f"-overlay={overlay}",
    )
    subprocess.run(["bash", "tests/oit/identity.sh", "reference"], env=env, check=True)
    inbox = dict(env, PGDATABASE="inbox")
    cols = "ledger,operator_id,message_id,ab_number,ab_selection,fingerprint"
    rows = sql(inbox, f"SELECT {cols} FROM freehand_messages ORDER BY message_id")
    assert len(rows) == 2 and rows == sql(
        channel,
        f"SELECT {cols} FROM oit_channel.first_send WHERE client_request_id IN ('one','two') ORDER BY message_id",
    )
    if history:
        assert sql(inbox, "SELECT ab_number,reply FROM freehand_messages ORDER BY ab_number") == [
            "AB-1|violet-original",
            "AB-2|green-original",
        ]
        return
    assert sql(inbox, "SELECT count(DISTINCT native_session),count(reply) FROM freehand_messages") == ["1|2"]
    print("Ordered AB selection and follow-up matched upstream, two replies in one native session")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--history", action="store_true")
    with ExitStack() as stack:
        verify(stack, parser.parse_args().history)
