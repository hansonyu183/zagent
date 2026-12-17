"""Trusted test parent for the pinned oit-go employee process. No management credentials."""
import base64
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
from urllib.request import Request, urlopen
from uuid import UUID

from tests.freehand.linked import sql
from tests.runtime.first_install import prepare
from tests.tools.acceptance import docker


def install(stack, path):
    host, manager, _, cmd = prepare(stack, "alice", "freehand", preferences_socket=str(path))
    cid = json.loads(subprocess.check_output(cmd, env=host))["containerId"]
    stack.callback(docker, "rm", "-fv", cid)
    return Path(host["PGHOST"]), manager, host


def build(root):
    # Use the upstream workspace recipe and its pinned channel/probe pair.
    rev = "4b1957c05b6702ed1282a3a7c3b6955b8cae5bae"
    upstream = root / "oit-go"
    upstream.mkdir()
    with subprocess.Popen(["git", "-C", os.environ["OIT_SRC"], "archive", rev], stdout=subprocess.PIPE) as archive:
        subprocess.run(["tar", "xf", "-", "-C", upstream], stdin=archive.stdout, check=True)
        assert archive.wait() == 0
    subprocess.run(["bash", "tests/firstsend/workspace.sh", root, Path.cwd()], cwd=upstream, check=True)
    subprocess.run(["go", "build", "-o", str(root) + "/", "./employeehost/cmd/employee",
                    "github.com/hansonyu183/zagent/cmd/zagent-presence"], cwd=upstream,
                   env=dict(os.environ, GOWORK=str(root / "go.work"), GOPROXY="off"), check=True)
    return upstream


def write(host, private, writer):
    root = private / "build"
    root.mkdir()
    upstream = build(root)
    subprocess.run(["createdb", "channel"], env=host, check=True)
    mapping = dict(host, PGDATABASE="channel")
    sql(mapping, (upstream / "internal/firstsend/schema.sql").read_text())
    ledger = root / "employee-ledger"
    ledger.write_text(json.dumps(dict(listen="127.0.0.1:0", ledgers=[dict(
        id="trial", driver="postgres", schema="isolated", dsn="dbname=ledger default_transaction_read_only=on")])))
    # Ed25519 PKCS#8 and SubjectPublicKeyInfo end with the raw 32-byte keys.
    key = subprocess.check_output(["openssl", "genpkey", "-algorithm", "ED25519", "-outform", "DER"])
    pub = subprocess.check_output(["openssl", "pkey", "-inform", "DER", "-pubout", "-outform", "DER"], input=key)
    config = root / "employee-host"
    config.touch(mode=0o600)
    config.write_text(json.dumps(dict(
        MappingDSN="dbname=channel", PlatformDSN="dbname=postgres", InboxDSN=f"host={private} dbname=postgres",
        MessageSeed=base64.b64encode(key[-32:]).decode(), MessagePublicKey=base64.b64encode(pub[-32:]).decode(),
        PresenceSeed=base64.b64encode(secrets.token_bytes(32)).decode(), PersonalMemory=True,
        PresenceBinary=str(root / "zagent-presence"), PresenceSocket=str(root / "presence"))))
    client, child = socket.socketpair()
    with client, child, subprocess.Popen([root / "employee", "-config", ledger, "-employee-host", config],
                                        env=host, stdin=child, stderr=subprocess.PIPE) as process:
        child.close()
        try:
            line = process.stderr.readline().decode().strip()
            address = line.split("OIT listening on ")[-1]
            assert address.startswith("127.0.0.1:") and address.split(":")[1].isdigit()
            request = Request(f"http://{address}/api/v1/_session/signin",
                              data=b'{"operator":"worker","password":"abc123"}',
                              headers={"Content-Type": "application/json", "X-OIT-Client": "service",
                                       "X-OIT-Ledger": "trial"})
            with urlopen(request, timeout=5) as response:
                auth = json.load(response)
            message = dict(ClientRequestID="preference-one", Entry="chat", Text="/记忆 记住 格式 列表")
            client.settimeout(30)
            client.sendall(json.dumps(dict(Ledger="trial", Token=auth["token"], CSRFToken=auth["csrfToken"],
                                           Input=message)).encode() + b"\n")
            with client.makefile() as stream:
                result = json.loads(stream.readline())
            assert result.get("State") == "completed" and result["Reply"] == "已记住格式=列表", result.get("error")
            client.close()
            assert process.wait(timeout=10) == 0
        finally:
            if process.poll() is None:
                process.kill()
    key = UUID(result["MessageID"])
    assert sql(mapping, """SELECT message_id FROM oit_channel.first_send WHERE attempted
        AND ledger='trial' AND operator_id='worker' AND client_request_id='preference-one'""") == [str(key)]
    assert sql(writer, f"""SELECT memory_version FROM freehand_messages WHERE message_id='{key}'
        AND ledger='trial' AND operator_id='worker' AND agent='alice' AND native_session IS NULL
        AND preferences='{{"格式":"列表"}}'::jsonb""") == ["1"]
