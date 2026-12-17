"""Exercise signed OIT text messages using private platform, channel and Inbox databases."""

import json
import os
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.acceptance import docker
from tests.freehand.inbox import fixture
from tests.freehand.linked import OIT, bind
from tests.freehand.quota import governance, management


def verify(stack):
    src = Path(os.getenv("OIT_SRC", "../oit-go")).resolve()
    rev = "bbf57716a5b14a6e18f55b8410ec68643c238f9c"
    assert subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=src, text=True).strip() == rev
    assert not subprocess.check_output(["git", "status", "--porcelain"], cwd=src)
    platform, settings = management(stack, OIT_URL=OIT)
    bind(stack, platform, settings, governance(platform, settings))
    root, env, box = fixture(stack)
    env.update(ZA40_KEY=str(root / "message.pub"), ZA40_PREPARED=str(root / "messages.json"))
    subprocess.run(["createdb", "channel"], env=env, check=True)
    channel = dict(env, PGDATABASE="channel")
    subprocess.run(
        ["psql", "-Xq", "-v", "ON_ERROR_STOP=1", "-f", src / "internal/firstsend/schema.sql"],
        env=channel,
        check=True,
    )
    overlay = root / "overlay.json"
    fixture_go = Path(__file__).resolve().parent / "testdata/prepare.go"
    overlay.write_text(
        json.dumps({"Replace": {str(src / "cmd/oit/httpapi/za40prepare_test.go"): str(fixture_go)}})
    )
    subprocess.run(
        [
            "go",
            "test",
            "-count=1",
            "-mod=readonly",
            f"-overlay={overlay}",
            "-run",
            "^TestPrepareSigned$",
            "./cmd/oit/httpapi",
        ],
        cwd=src,
        env=channel,
        check=True,
    )
    subprocess.run(
        ["go", "test", "-v", "-count=1", "-race", "./adapters/freehand/firstsend"],
        env=dict(
            env,
            ZA40_PLATFORM=str(platform),
            OIT_URL=OIT,
            ZA40_INBOX_BOX=box,
            ZA40_VECTOR=str(src / "internal/firstsend/testdata/message-v1.json"),
        ),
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
