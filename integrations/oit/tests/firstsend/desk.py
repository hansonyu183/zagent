"""Exercise the real parent and employee with a deliberately unavailable entry."""
import base64
import json
import os
from pathlib import Path
import pty
import secrets
import select
import subprocess
import sys

root = Path(sys.argv[1])
record = root / "request"
private = subprocess.check_output(["openssl", "genpkey", "-algorithm", "ED25519", "-outform", "DER"])
public = subprocess.check_output(["openssl", "pkey", "-inform", "DER", "-pubout", "-outform", "DER"], input=private)


def encode(raw):
    return base64.b64encode(raw[-32:]).decode()


(root / "host").write_text(json.dumps(dict(
    MappingDSN="dbname=postgres", PlatformDSN="dbname=platform", InboxDSN="dbname=inbox",
    MessageSeed=encode(private), MessagePublicKey=encode(public), PresenceSeed=encode(secrets.token_bytes(32)),
    PresenceBinary=str(root / "unused"), PresenceSocket=str(root / "absent"))))
(root / "ledger").write_text(json.dumps(dict(listen="127.0.0.1:0", ledgers=[dict(
    id="east", driver="postgres", schema="isolated", dsn="dbname=east default_transaction_read_only=on")])))


def submit(user, resume=False):
    args = [root / "desk", "-employee", root / "employee", "-oit", address,
            "-employee-host", root / "host", "-record", record]
    master, slave = pty.openpty()
    transcript = bytearray()
    try:
        with subprocess.Popen(args + (["-resume"] if resume else []), stdin=slave) as p:
            def enter(prompt, value):
                start = len(transcript)
                while prompt.encode() not in transcript[start:]:
                    assert select.select([master], [], [], 10)[0], prompt
                    transcript.extend(os.read(master, 4096))
                os.write(master, (value+"\r").encode())

            try:
                enter("账套", "east")
                enter("操作员", user)
                enter("OIT 口令", "abc123")
                if not resume:
                    enter("聊天", "3")
                    enter("收货单号", "AB-1")
                    enter("续聊", "")
                    enter("交办内容", "核对收货")
                if user == "worker":
                    enter("其他输入取消", "发送")
                assert p.wait(timeout=15) == 1
                while select.select([master], [], [], .1)[0]:
                    transcript.extend(os.read(master, 4096))
            finally:
                if p.poll() is None:
                    p.kill()
    finally:
        os.close(master)
        os.close(slave)
    text = transcript.decode()
    assert "abc123" not in text
    return text


def mapping():
    return subprocess.check_output(["psql", "-XAt", "-c", """
        SELECT ledger,operator_id,entry,ab_number,attempted,client_request_id,message_id,conversation_id
        FROM oit_channel.first_send"""], text=True).strip().split("|")


with subprocess.Popen([root / "oit", "-config", root / "ledger"], stderr=subprocess.PIPE) as server:
    try:
        address = server.stderr.readline().decode().strip().split("OIT listening on ")[1]
        first = submit("worker")
        row = mapping()
        assert row[:5] == ["east", "worker", "business", "AB-1", "f"], row[:5]
        saved = record.read_bytes()
        assert json.loads(saved)["Input"]["ClientRequestID"] == row[5]
        assert not any(k in saved.lower() for k in (b"token", b"password", b"abc123"))
        other = submit("manager", True)
        assert "原记录不可用" in other and "核对收货" not in other
        again = submit("worker", True)
        assert record.read_bytes() == saved and mapping() == row
        for text in (first, again):
            assert all(field in text for field in [*row[5:], "核对收货", "回执未确认"])
        print("Real desk and employee: AB reference, same IDs after restart, wrong employee blocked, no delivery.")
    finally:
        server.terminate()
