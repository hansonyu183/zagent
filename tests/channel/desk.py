"""Exercise the real employee terminal and its pinned Freehand child in an offline sandbox."""
import argparse
import base64
import json
import os
import pty
import select
import subprocess
import tempfile
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.inbox import private_database
from tests.freehand.linked import sql
from tests.scheduler.acceptance import wait
from tests.runtime.first_install import prepare
from tests.runtime.host import cold_hot
from tests.tools.acceptance import docker


def keys():
    der = subprocess.check_output(["openssl", "genpkey", "-algorithm", "ED25519", "-outform", "DER"])
    public = subprocess.check_output(["openssl", "pkey", "-inform", "DER", "-pubout", "-outform", "DER"], input=der)
    return base64.b64encode(der[-32:]).decode(), public[-32:]


def submit(root, host, record, conversation=None, *, resume=False, original=None, expected_exit=0):
    args = [root / "oit-desk", "-employee", root / "employee", "-config", root / "ledger",
            "-employee-host", root / "host", "-record", record]
    if original:
        args.append("-reconcile")
    elif resume:
        args.append("-resume")
    master, slave = pty.openpty()
    transcript = bytearray()

    def enter(prompt, value):
        start = len(transcript)
        while prompt.encode() not in transcript[start:]:
            assert select.select([master], [], [], 10)[0], prompt
            transcript.extend(os.read(master, 4096))
        os.write(master, (value + "\r").encode())

    try:
        with subprocess.Popen(args, stdin=slave, env=host) as process:
            try:
                enter("账套", "trial")
                enter("操作员", "worker")
                enter("OIT 口令", "abc123")
                if original:
                    enter("原消息 ID", original[0])
                    enter("原会话 ID", original[1])
                else:
                    if not resume:
                        enter("聊天", "1" if conversation else "2")
                        enter("续聊", conversation or "")
                        enter("交办内容", "hot-marker" if conversation else "cold-marker")
                    enter("其他输入取消", "发送")
                code = process.wait(timeout=60)
                while select.select([master], [], [], .1)[0]:
                    transcript.extend(os.read(master, 4096))
                assert code == expected_exit, "employee terminal did not complete"
            finally:
                if process.poll() is None:
                    process.kill()
    finally:
        os.close(master)
        os.close(slave)
    return transcript.decode()


def check_restart(root, host, manager, mapping, inbox, cid, first):
    mid, conversation, reply = first
    sid, = sql(inbox, "SELECT native_session FROM freehand_messages WHERE turn=1")
    transcript = ("exec", cid, "cat", f"/workspace/.freehand/sessions/{sid}/transcript.json")
    before = docker(*transcript)
    started = ("inspect", "-f", "{{.State.StartedAt}}", cid)
    original_boot = docker(*started)
    record = root / "interrupted"
    # SHARE permits Probe's SELECT. The first blocked INSERT has already passed
    # signed delivery checks. Release it only after restarting the same target.
    with ThreadPoolExecutor(1) as pool, subprocess.Popen(
        ["psql", "-XqAt", "-v", "ON_ERROR_STOP=1"], env=inbox,
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
    ) as lock:
        try:
            print("BEGIN; LOCK freehand_messages IN SHARE MODE; SELECT 1;", file=lock.stdin, flush=True)
            assert lock.stdout.readline().strip() == "1"
            turn = pool.submit(submit, root, host, record, conversation, expected_exit=1)
            wait(lambda: sql(inbox, """SELECT 1 FROM pg_locks WHERE relation='freehand_messages'::regclass
                AND mode='RowExclusiveLock' AND NOT granted"""))
            docker("restart", "-t", "1", cid)
            assert docker(*started) != original_boot
        finally:
            lock.communicate("COMMIT;")
        assert lock.returncode == 0
        interrupted = turn.result()

    pending, = sql(mapping, """SELECT message_id FROM oit_channel.first_send
        WHERE attempted AND entry='chat'""")
    assert sql(inbox, "SELECT message_id,conversation,turn,reply FROM freehand_messages ORDER BY turn") == [
        f"{mid}|{conversation}|1|{reply}", f"{pending}|{conversation}||"]
    read = submit(root, host, record, original=(pending, conversation), expected_exit=1)
    for output in (interrupted, read):
        assert f'消息 "{pending}"  会话 "{conversation}"' in output
        assert "回执未确认" in output and "回复" not in output
    done = submit(root, host, root / "business", original=(mid, conversation))
    assert f'消息 "{mid}"  会话 "{conversation}"' in done and f'回复 "{reply}"' in done
    assert docker(*transcript) == before
    assert not sql(manager, "SELECT 1 FROM management_operations WHERE action LIKE 'presence/%'")


def verify(stack, reconcile, restart):
    root = Path(stack.enter_context(tempfile.TemporaryDirectory(dir="/tmp"))).resolve() / "channel"
    subprocess.run(["adapters/channel/build.sh", root], env=dict(os.environ, GOPROXY="off"), check=True)
    private, inbox = private_database(stack, "/tmp")
    sql(inbox, (root / "inbox.sql").read_text())
    seed, public = keys()
    socket = str(root / "presence")
    host, manager, _, cmd = prepare(stack, "alice", presence=(socket, base64.urlsafe_b64encode(public).decode().rstrip("=")))
    cid = json.loads(subprocess.check_output(cmd, env=host))["containerId"]
    stack.callback(docker, "rm", "-fv", cid)
    subprocess.run(["createdb", "channel"], env=host, check=True)
    mapping = dict(host, PGDATABASE="channel")
    sql(mapping, (root / "channel.sql").read_text())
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

    if restart:
        deliver("business")
        check_restart(root, host, manager, mapping, inbox, cid, receipts[0])
        return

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
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--reconcile", action="store_true")
    mode.add_argument("--restart", action="store_true")
    args = parser.parse_args()
    with ExitStack() as stack:
        verify(stack, args.reconcile, args.restart)
