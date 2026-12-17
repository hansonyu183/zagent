"""Run the private host adapter across independent processes and a sandbox restart."""

import argparse
import json
import os
import subprocess
import tempfile
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.acceptance import docker, upload
from tests.freehand.configuration import offline_sandbox
from tests.freehand.linked import sql
from tests.freehand.quota import postgres


def private_database(stack, directory):
    root = Path(stack.enter_context(tempfile.TemporaryDirectory(dir=directory))).resolve()
    env = {k: v for k, v in os.environ.items() if not k.startswith("PG")}
    env.update(PGHOST=str(root), PGUSER="postgres", PGDATABASE="postgres")
    postgres(stack, root)
    return root, env


def upgrade(stack):
    _, env = private_database(stack, None)
    subprocess.run(
        ["go", "test", "-count=1", "-run", "^TestInboxUpgrade$", "./adapters/freehand"],
        env=dict(env, ZA40_INBOX_UPGRADE="1"),
        check=True,
    )
    query = """
    SELECT message_id, native_session, turn, ab_number, ab_selection, payable_filters
    FROM freehand_messages ORDER BY message_id
    """
    assert sql(env, query) == [
        "a|session|0|||f", "lost||0|||f", "new|||AB1||f", "stop|other|0|||f", "z|session|0|||f",
    ]


def fixture(stack, model="probe"):
    root, env = private_database(stack, "/tmp")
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
                "model": model,
                "gateway": "http://127.0.0.1:8080/v1",
                "native": {},
            }
        ),
    )
    return root, env, box


def verify(stack):
    _, env, box = fixture(stack)
    for phase in ("first", "restart", "lost", "cancel"):
        if phase == "restart":
            docker("restart", "-t", "1", box)
        if phase == "cancel":
            docker(
                "exec",
                "-d",
                box,
                "python",
                "/tmp/capture.py",
                "--tool",
                "touch running; sleep 30; touch late",
            )
            docker(
                "exec",
                box,
                "sh",
                "-ec",
                "for i in $(seq 50); do test ! -f /tmp/ready || exit 0; sleep .1; done; exit 1",
            )
        subprocess.run(
            ["go", "test", "-count=1", "-run", "^TestInbox$", "./adapters/freehand"],
            env=dict(env, ZA40_INBOX_BOX=box, ZA40_INBOX_PHASE=phase),
            check=True,
        )
        body = docker("exec", box, "cat", "/tmp/request")
        if phase == "cancel":
            assert "cancel-marker" in body
            docker("exec", box, "sh", "-ec", "test -f running; test ! -e late")
            print("cancel verified, prior marker retained", flush=True)
            continue
        assert "first-local-marker" in body
        if phase != "first":
            assert "continue-local-marker" in body
        if phase == "lost":
            assert "lost-result-marker" in body
        print(phase, "verified", flush=True)
    query = """
    SELECT count(*), count(DISTINCT native_session), count(reply),
      count(*) FILTER (WHERE message_id='m3' AND reply IS NULL AND native_session IS NULL),
      count(*) FILTER (WHERE message_id='m5' AND reply IS NULL AND native_session IS NOT NULL)
    FROM freehand_messages
    """
    assert subprocess.check_output(["psql", "-XAtc", query], env=env, text=True).strip() == "4|2|2|1|1"


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--upgrade", action="store_true")
    args = parser.parse_args()
    with ExitStack() as stack:
        if args.upgrade:
            upgrade(stack)
        else:
            verify(stack)
