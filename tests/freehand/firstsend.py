"""Pass real Prepare output into the private Inbox, with separate temporary databases."""

import json
import os
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.acceptance import docker
from tests.freehand.inbox import fixture


def verify(stack):
    src = Path(os.getenv("OIT_SRC", "../oit-go")).resolve()
    rev = "8adcc11ce3e1c87d5d6eb41a3dc6489b567f4aec"
    assert subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=src, text=True).strip() == rev
    assert not subprocess.check_output(["git", "status", "--porcelain"], cwd=src)
    root, env, box = fixture(stack)
    subprocess.run(["createdb", "channel"], env=env, check=True)
    channel = dict(env, PGDATABASE="channel")
    subprocess.run(
        ["psql", "-Xq", "-v", "ON_ERROR_STOP=1", "-f", src / "internal/firstsend/schema.sql"],
        env=channel,
        check=True,
    )
    overlay = root / "overlay.json"
    fixture_go = Path(__file__).resolve().parent / "testdata/prepare.go"
    overlay.write_text(json.dumps({"Replace": {str(src / "cmd/za40prepare/main.go"): str(fixture_go)}}))
    messages = root / "messages.json"
    messages.write_bytes(
        subprocess.check_output(
            ["go", "run", "-mod=readonly", f"-overlay={overlay}", "./cmd/za40prepare"], cwd=src, env=channel
        )
    )
    subprocess.run(
        ["go", "test", "-count=1", "-run", "^TestFirstSend$", "./adapters/freehand"],
        env=dict(env, ZA40_PREPARED=str(messages), ZA40_INBOX_BOX=box),
        check=True,
    )
    body = docker("exec", box, "cat", "/tmp/request")
    assert "first-local-marker" in body and "continue-local-marker" in body

    def rows(database, query):
        return subprocess.check_output(["psql", "-XAtc", query], env=database, text=True).splitlines()

    cols = "ledger,operator_id,message_id,conversation_id,fingerprint"
    upstream = rows(channel, f"SELECT {cols} FROM oit_channel.first_send ORDER BY message_id")
    received = rows(
        env,
        "SELECT ledger,operator_id,message_id,conversation,fingerprint FROM freehand_messages WHERE agent='alice' AND reply IS NOT NULL ORDER BY message_id",
    )
    assert len(upstream) == 2 and upstream == received
    assert rows(env, "SELECT count(*), count(DISTINCT native_session) FROM freehand_messages") == ["2|1"]
    print("oit-go", rev, "two matching deliveries, one native session")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
