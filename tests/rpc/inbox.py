"""Signed text delivery to an already running Codex or Pi sandbox."""

import hashlib
import json
import os
import secrets
import subprocess
from contextlib import ExitStack

from tests.freehand.acceptance import docker, upload
from tests.freehand.configuration import offline_sandbox
from tests.freehand.firstsend import check_messages, signer, source
from tests.freehand.linked import OIT, bind
from tests.freehand.quota import governance, management
from tests.rpc.acceptance import shell_fixture


def configure(cid, model):
    snapshot = json.dumps(
        {
            "model": model,
            "gateway": "http://127.0.0.1:8080/v1",
            "shell": "allow",
            "enterprise": "company",
            "department": "sales",
            "agent": "trial",
        },
        sort_keys=True,
    )
    upload(cid, "/etc/zagent-runtime.json", snapshot)
    return hashlib.sha256(snapshot.encode()).hexdigest()


def verify(stack, framework):
    src = source()
    root, host = management(stack, directory=None, OIT_URL=OIT)
    govern = governance(root, host)
    bind(stack, root, host, govern)
    shell_fixture(govern, ["alice"])
    assert (
        govern("check", agent="alice", resource="operation:shell:call")["decision"]
        == "allow"
    )
    govern(
        "key",
        id="local",
        account="test",
        provider="script",
        secret=secrets.token_hex(16),
    )
    govern("model", agent="alice", model="gpt-5.4", key="local", rate=2)
    (model,) = [r["model"] for r in govern("models") if r["agent"] == "alice"]
    cid = offline_sandbox(stack, "za49:inbox-" + framework, agent="alice")
    print(docker("exec", cid, framework, "--version"), flush=True)
    configure(cid, model)
    subprocess.run(["createdb", "inbox"], env=host, check=True)
    probe = root / "receiver"
    subprocess.run(
        ["go", "test", "-race", "-c", "-o", probe, "./adapters/freehand/firstsend"],
        check=True,
    )
    files, channel = signer(root, src, host)
    subprocess.run(
        [root / "sign", "-test.run=^TestPrepareSigned$"], env=channel, check=True
    )
    for phase in ("cold", "hot"):
        if phase == "hot":
            docker("restart", "-t", "1", cid)
        docker("exec", cid, "rm", "-f", "/tmp/ready")
        docker("exec", "-d", cid, "python", "/tmp/capture.py", "--inbox")
        docker(
            "exec",
            cid,
            "sh",
            "-ec",
            "for i in $(seq 50); do test ! -f /tmp/ready || exit 0; sleep .1; done; exit 1",
        )
        subprocess.run(
            [probe, "-test.run=^TestFirstSend$", "-test.timeout=45s"],
            env=dict(
                host,
                **files,
                ZA40_PHASE=phase,
                ZA49_TARGET=cid,
                ZAGENT_SOCKET=os.environ["ZAGENT_SOCKET"],
            ),
            check=True,
        )
    check_messages(host, channel)
    assert docker("exec", cid, "cat", "/workspace/calls").splitlines() == [
        "recorded",
        "continued",
    ]
    print(
        framework, "two signed IDs, two calls, one session across restart", flush=True
    )


if __name__ == "__main__":
    assert os.environ["DOCKER_HOST"] == "unix://" + os.environ["ZAGENT_SOCKET"]
    for name in ("codex", "pi"):
        with ExitStack() as stack:
            verify(stack, name)
