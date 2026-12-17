"""Exercise the real employee terminal and its pinned Freehand child in an offline sandbox."""
import argparse
import base64
import json
import os
import pty
import select
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.channel.reconcile import workspace
from tests.freehand.inbox import private_database
from tests.freehand.linked import archive_oit, sql
from tests.runtime.first_install import prepare
from tests.runtime.host import cold_hot
from tests.tools.acceptance import docker


def keys():
    der = subprocess.check_output(["openssl", "genpkey", "-algorithm", "ED25519", "-outform", "DER"])
    public = subprocess.check_output(["openssl", "pkey", "-inform", "DER", "-pubout", "-outform", "DER"], input=der)
    return base64.b64encode(der[-32:]).decode(), public[-32:]


def submit(root, host, record, conversation=None, *, resume=False, original=None, expected_exit=0,
           operator="worker", chat=None, measure=None):
    args = [root / "desk", "-employee", root / "employee", "-config", root / "ledger",
            "-employee-host", root / "host", "-record", record]
    if original:
        args.append("-reconcile")
    elif resume:
        args.append("-resume")
    master, slave = pty.openpty()
    transcript = bytearray()
    sample = None

    def enter(prompt, value, observe=None):
        start = len(transcript)
        while prompt.encode() not in transcript[start:]:
            assert select.select([master], [], [], 10)[0], prompt
            transcript.extend(os.read(master, 4096))
        if observe:
            return observe(master, transcript.decode())
        os.write(master, (value + "\r").encode())

    try:
        with subprocess.Popen(args, stdin=slave, env=host) as process:
            try:
                enter("账套", "trial")
                enter("操作员", operator)
                enter("OIT 口令", "abc123")
                if original:
                    enter("原消息 ID", original[0])
                    enter("原会话 ID", original[1])
                else:
                    if not resume:
                        enter("聊天", "1" if conversation or chat else "2")
                        enter("续聊", conversation or "")
                        body = "hot-marker" if conversation else "cold-marker"
                        enter("交办内容", chat or body)
                    sample = enter("其他输入取消", "发送", measure)
                code = process.wait(timeout=60)
                assert code == expected_exit, "employee terminal did not complete"
                if sample is not None:
                    return sample
                while select.select([master], [], [], .1)[0]:
                    transcript.extend(os.read(master, 4096))
            finally:
                if process.poll() is None:
                    process.kill()
    finally:
        os.close(master)
        os.close(slave)
    return transcript.decode()


def fixture(stack, reconcile=False):
    if reconcile:
        root, upstream = workspace(stack, "6bc849fb1b91ef70029fd9c8af1590bcbbae3c6d")
        desk = upstream
    else:
        root, upstream = workspace(stack)
        desk = root / "terminal"
        archive_oit(desk, "c2c0a1db25fe802e7c41b6ccffd7c1d7ab25405c")
    subprocess.run(["go", "build", "-o", root / "desk", "./cmd/oit-desk"], cwd=desk,
                   env=dict(os.environ, GOWORK="off", GOPROXY="off"), check=True)
    subprocess.run(["go", "build", "-o", str(root) + "/", "./employeehost/cmd/employee",
                    "github.com/hansonyu183/zagent/cmd/zagent-presence"], cwd=upstream,
                   env=dict(os.environ, GOWORK=str(root / "go.work"), GOPROXY="off"), check=True)
    private, inbox = private_database(stack, "/tmp")
    sql(inbox, subprocess.check_output(["go", "run", "tests/channel/testdata/schema.go"], text=True))
    seed, public = keys()
    socket = str(root / "presence")
    host, manager, govern, cmd = prepare(stack, "alice", presence=(socket, base64.urlsafe_b64encode(public).decode().rstrip("=")))
    subprocess.run(["createdb", "channel"], env=host, check=True)
    mapping = dict(host, PGDATABASE="channel")
    sql(mapping, (upstream / "internal/firstsend/schema.sql").read_text())
    config = root / "host"
    config.touch(mode=0o600)
    msg, key = keys()
    config.write_text(json.dumps(dict(
        MappingDSN="dbname=channel", PlatformDSN="dbname=postgres", InboxDSN=f"host={private} dbname=postgres",
        MessageSeed=msg, MessagePublicKey=base64.b64encode(key).decode(), PresenceSeed=seed,
        PresenceBinary=str(root / "zagent-presence"), PresenceSocket=socket)))
    ledger = json.loads((Path(host["PGHOST"]) / "config").read_text())
    ledger["listen"] = "127.0.0.1:0"
    ledger["ledgers"][0]["dsn"] += " default_transaction_read_only=on"
    (root / "ledger").write_text(json.dumps(ledger))

    return root, host, manager, mapping, inbox, govern, cmd


def verify(stack, reconcile):
    root, host, manager, mapping, inbox, _, cmd = fixture(stack, reconcile)
    cid = json.loads(subprocess.check_output(cmd, env=host))["containerId"]
    stack.callback(docker, "rm", "-fv", cid)
    receipts = []

    def deliver(phase):
        business = phase != "hot"
        text = submit(root, host, root / phase, None if business else receipts[0][1])
        expected = "recorded" if business else "continued"
        request = json.loads((root / phase).read_text())["Input"]["ClientRequestID"]
        row, = sql(mapping, f"""SELECT message_id,conversation_id,client_request_id FROM oit_channel.first_send
            WHERE attempted AND ledger='trial' AND operator_id='worker' AND entry='{"business" if business else "chat"}'""")
        mid, conversation, key = row.split("|")
        assert key == request
        assert f'消息 "{mid}"  会话 "{conversation}"' in text
        assert '状态 "completed"' in text and f'回复 "{expected}"' in text
        receipts.append((mid, conversation, expected))

    if reconcile:
        # Create one real receipt on the running Agent. Only -reconcile may follow.
        deliver("business")
        mid, conversation, reply = receipts[0]
        record = root / "business"

        def snapshot():
            return (record.read_bytes(), sql(mapping, "SELECT message_id, xmin FROM oit_channel.first_send"),
                    sql(inbox, "SELECT message_id, xmin FROM freehand_messages"))

        before = snapshot()
        row, = sql(inbox, "SELECT native_session,message_id,conversation,reply FROM freehand_messages WHERE turn=1")
        sid, *stored = row.split("|")
        assert stored == [mid, conversation, reply]
        transcript = ("exec", cid, "cat", f"/workspace/.freehand/sessions/{sid}/transcript.json")
        initial = docker(*transcript)
        state = ("inspect", "-f", "{{.State.Status}} {{.State.StartedAt}}", cid)
        for sleeping in (False, True):
            if sleeping:
                docker("stop", "-t", "1", cid)
            prior = docker(*state)
            assert prior.split()[0] == ("exited" if sleeping else "running")
            text = submit(root, host, record, original=(mid, conversation), expected_exit=1 if sleeping else 0)
            assert f'消息 "{mid}"  会话 "{conversation}"' in text and "cold-marker" not in text
            if sleeping:
                assert "入口尚未就绪" in text and "回复" not in text and reply not in text
            else:
                assert '状态 "completed"' in text and f'回复 "{reply}"' in text
                assert docker(*transcript) == initial
            assert snapshot() == before and docker(*state) == prior
        assert not sql(manager, "SELECT 1 FROM management_operations WHERE action LIKE 'presence/%'")
        return

    cold_hot(cid, deliver)
    first, second = receipts
    assert first[1] == second[1] and first[0] != second[0]
    restored = submit(root, host, root / "cold", resume=True)
    assert f'消息 "{first[0]}"  会话 "{first[1]}"' in restored and '回复 "recorded"' in restored
    assert sql(inbox, """SELECT message_id,conversation,reply FROM freehand_messages
        WHERE ledger='trial' AND operator_id='worker' AND agent='alice' ORDER BY turn""") == ["|".join(r) for r in receipts]
    sid, = sql(inbox, "SELECT DISTINCT native_session FROM freehand_messages")
    log = docker("exec", cid, "cat", f"/workspace/.freehand/sessions/{sid}/transcript.json")
    assert [m["content"] for m in json.loads(log)["items"] if m["role"] == "assistant"] == ["recorded", "continued"]
    assert sql(manager, """SELECT action,code FROM management_operations
        WHERE action LIKE 'presence/%' ORDER BY action""") == ["presence/status|200", "presence/wake|200"]


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--reconcile", action="store_true")
    args = parser.parse_args()
    with ExitStack() as stack:
        verify(stack, args.reconcile)
