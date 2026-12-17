"""D2 admission for a single local inference in an isolated test cluster."""

import json
import os
import secrets
import socket
import subprocess
import tempfile
import time
from pathlib import Path


def postgres(stack, root):
    cluster = root / "data"
    subprocess.run(
        ["initdb", "-D", cluster, "-U", "postgres", "--auth=trust", "--no-locale", "-E", "UTF8"],
        stdout=subprocess.DEVNULL,
        check=True,
    )
    ctl = ["pg_ctl", "-D", cluster, "-s", "-w"]
    subprocess.run([*ctl, "-l", root / "pg.log", "-o", f"-k {root} -h ''", "start"], check=True)
    stack.callback(subprocess.run, [*ctl, "stop"], check=True)
    return ctl


def management(stack, *, directory="/tmp", **options):
    root = Path(stack.enter_context(tempfile.TemporaryDirectory(dir=directory))).resolve()
    subprocess.run(
        ["go", "build", "-o", str(root) + "/", "./cmd/zagent", "./cmd/zagentctl", "./cmd/zagent-quota"],
        check=True,
    )
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    env = {
        **options,
        "PATH": os.environ["PATH"],
        "PGHOST": str(root),
        "PGDATABASE": "postgres",
        "PGUSER": "postgres",
        "ZAGENT_PORT": str(port),
        "ZAGENT_OPERATOR": "admin",
        "ZAGENT_PASSWORD": secrets.token_hex(20),
        "ZAGENT_VAULT_KEY": secrets.token_hex(32),
    }
    postgres(stack, root)
    service = stack.enter_context(subprocess.Popen([root / "zagent"], env=env))
    stack.callback(service.terminate)
    for _ in range(100):
        if service.poll() is not None:
            raise RuntimeError("management startup failed")
        with socket.socket() as probe:
            if probe.connect_ex(("127.0.0.1", port)) == 0:
                return root, env
        time.sleep(0.05)
    raise TimeoutError("management not ready")


def setup(stack, model, provider):
    root, env = management(stack)
    govern = governance(root, env)
    request, settle = controls(root, env, "lab")

    govern("create", kind="user", id="owner")
    govern("create", kind="dedicated", id="lab", owner="owner", department="test")
    govern("activate", agent="lab", enabled=True)
    secret = secrets.token_hex(16)
    govern("key", id="local", account="test", provider=provider, secret=secret)
    govern("model", agent="lab", model=model, key="local", rate=2)

    return govern, request, settle, secret


def governance(root, env):
    def govern(action, **params):
        output = subprocess.check_output(
            [root / "zagentctl", "govern", action],
            env=env,
            text=True,
            input=env["ZAGENT_PASSWORD"] + "\n" + json.dumps(params),
        )
        return json.loads(output)["data"]

    return govern


def controls(root, env, agent):
    def request():
        read, write = os.pipe()
        with os.fdopen(read, "rb") as incoming:
            with os.fdopen(write, "wb"):
                proc = subprocess.run(
                    ["sh", "-c", f'exec "$1" reserve 3>&{write}', "sh", root / "zagent-quota"],
                    pass_fds=(write,),
                    env=env,
                    input=json.dumps({"agent": agent, "tokens": 4096}).encode(),
                    capture_output=True,
                    check=False,
                )
            return proc, incoming.read()

    def settle(grant, tokens):
        subprocess.run(
            [root / "zagent-quota", "settle"],
            input=json.dumps({"id": grant["id"], "tokens": tokens}),
            env=env,
            text=True,
            check=True,
        )

    return request, settle


def reserve(stack, model):
    govern, request, record, secret = setup(stack, model, "llama")
    govern("limits", scope="agent:lab", day={"requests": 1})
    proc, key = request()
    assert proc.returncode == 0 and key.decode() == secret
    grant = json.loads(proc.stdout)
    assert grant["model"] == model and grant["provider"] == "llama"

    def settle(tokens):
        record(grant, tokens)
        report = govern("usage", scope="agent:lab")
        assert report["concurrent"] == 0 and report["day"] == {
            "tokens": tokens,
            "cost": tokens * 2,
            "requests": 1,
        }
        proc, key = request()
        assert proc.returncode == 1 and proc.stderr.strip() == b"quota exhausted" and not key
        print("D2", report["day"], "next request denied")

    return grant["model"], settle
