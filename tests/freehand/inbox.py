"""Run the private host adapter across independent processes and a sandbox restart."""

import json
import os
import subprocess
import tempfile
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.acceptance import docker, upload
from tests.freehand.configuration import offline_sandbox


def verify(stack):
    root = Path(stack.enter_context(tempfile.TemporaryDirectory(dir="/tmp"))).resolve()
    env = {k: v for k, v in os.environ.items() if not k.startswith("PG")}
    env.update(PGHOST=str(root), PGUSER="postgres", PGDATABASE="postgres")
    subprocess.run(
        ["initdb", "-D", root / "data", "-U", "postgres", "-A", "trust", "--no-locale", "-E", "UTF8"],
        check=True,
        stdout=subprocess.DEVNULL,
    )
    ctl = ["pg_ctl", "-D", root / "data", "-l", root / "pg.log", "-w"]
    subprocess.run([*ctl, "-o", f"-k {root} -h ''", "start"], check=True)
    stack.callback(subprocess.run, [*ctl, "stop"], check=True)
    box = offline_sandbox(stack, "za40:local")
    print(docker("exec", box, "freehand", "--version"))
    upload(
        box,
        "/etc/zagent-freehand.json",
        json.dumps(
            {
                "enterprise": "company",
                "department": "sales",
                "agent": "trial",
                "model": "probe",
                "gateway": "http://127.0.0.1:8080/v1",
                "native": {},
            }
        ),
    )
    for phase in ("first", "restart", "lost"):
        if phase == "restart":
            docker("restart", "-t", "1", box)
        subprocess.run(
            ["go", "test", "-count=1", "-run", "^TestInbox$", "./adapters/freehand"],
            env=dict(env, ZA40_INBOX_BOX=box, ZA40_INBOX_PHASE=phase),
            check=True,
        )
        body = docker("exec", box, "cat", "/tmp/request")
        assert "first-local-marker" in body
        if phase != "first":
            assert "continue-local-marker" in body
        if phase == "lost":
            assert "lost-result-marker" in body
        print(phase, "verified", flush=True)
    query = "SELECT count(*), count(DISTINCT native_session), count(reply), count(*) FILTER (WHERE message_id='m3' AND reply IS NULL) FROM freehand_messages"
    assert subprocess.check_output(["psql", "-XAtc", query], env=env, text=True).strip() == "3|1|2|1"


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
