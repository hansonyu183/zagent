"""Exercise signed OIT text messages using private platform, channel and Inbox databases."""

import json
import os
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.linked import OIT, sql
from tests.runtime.host import cold_hot, installed
from tests.tools.acceptance import docker


def verify(stack):
    src = Path(os.getenv("OIT_SRC", "../oit-go")).resolve()
    rev = "bbf57716a5b14a6e18f55b8410ec68643c238f9c"
    assert subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=src, text=True).strip() == rev
    assert not subprocess.check_output(["git", "status", "--porcelain"], cwd=src)
    host, govern, cid, stop = installed(stack, "alice")
    root = Path(host["PGHOST"])
    probe = root / "signed"
    subprocess.run(
        ["go", "test", "-race", "-c", "-o", probe, "./adapters/freehand/firstsend"],
        check=True,
    )
    subprocess.run(["createdb", "inbox"], env=host, check=True)
    files = {
        "ZA40_KEY": str(root / "message.pub"),
        "ZA40_PREPARED": str(root / "messages.json"),
    }
    if os.getenv("ZA40_UPDATE") == "1":
        files["ZA40_FRESH"] = str(root / "fresh.json")
    subprocess.run(["createdb", "channel"], env=host, check=True)
    channel = {k: host[k] for k in ("PGHOST", "PGUSER", "PATH")}
    channel.update(files, PGDATABASE="channel", HOME=os.environ["HOME"], GOPROXY="off")
    subprocess.run(
        [
            "psql",
            "-Xq",
            "-v",
            "ON_ERROR_STOP=1",
            "-f",
            src / "internal/firstsend/schema.sql",
        ],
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

    def deliver(phase):
        tests = "^Test(FirstSend|MessageVector)$" if phase == "cold" else "^TestFirstSend$"
        subprocess.run(
            [probe, "-test.v", f"-test.run={tests}", "-test.timeout=45s"],
            env=dict(
                host,
                **files,
                ZA40_PHASE=phase,
                OIT_URL=OIT,
                ZA40_VECTOR=str(src / "internal/firstsend/testdata/message-v1.json"),
            ),
            check=True,
        )

    update = "ZA40_FRESH" in files
    if update:
        deliver("cold")
        govern("instructions", scope="agent:alice", content="alice-rule-v2", expectedVersion=0)
        desired = govern("configuration", agent="alice")
        assert desired["desiredVersion"] == 2 and not desired.get("appliedVersion")
        stop()
        assert docker("inspect", "-f", "{{.State.Status}}", cid) == "exited"
        cmd = [root / "first", "-update-stopped", "-agent", "alice", "-version", "2"]
        receipt = json.loads(subprocess.check_output(cmd, env=host))
        assert receipt["containerId"] == cid and receipt["loaded"] and receipt["digest"] == desired["digest"]
        assert receipt["appliedVersion"] == govern("configuration", agent="alice")["appliedVersion"] == 2
        deliver("updated")
    else:
        cold_hot(cid, deliver)
    inbox = dict(host, PGDATABASE="inbox")
    cols = "ledger,operator_id,message_id,conversation_id,fingerprint"
    upstream = sql(channel, f"SELECT {cols} FROM oit_channel.first_send ORDER BY message_id")
    received = sql(
        inbox,
        "SELECT ledger,operator_id,message_id,conversation,fingerprint FROM freehand_messages WHERE agent='alice' ORDER BY message_id",
    )
    if update:
        assert upstream == received
        assert sql(inbox, """SELECT count(*), count(DISTINCT conversation), count(DISTINCT native_session),
            count(reply) FROM freehand_messages""") == ["3|2|2|2"]
        print("alice v2: original reply retained, changed revision refused, fresh session used new instructions")
        return
    assert len(upstream) == 2 and upstream == received
    assert sql(inbox, "SELECT count(*), count(DISTINCT native_session) FROM freehand_messages") == ["2|1"]
    print("oit-go", rev, "cold + hot, two matching deliveries, one native session")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
