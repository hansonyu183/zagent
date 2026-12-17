"""Run python -B -m tests.rpc.acceptance on a dedicated Docker engine."""

import json
import subprocess
import threading
import uuid
from contextlib import ExitStack
from functools import partial
from pathlib import Path

from tests.freehand.acceptance import cancel, docker, turn, upload
from tests.freehand.quota import setup

HERE = Path(__file__).resolve().parent
RUN = ["python", "-I", "/opt/agent-runtime.py"]


def shell_fixture(govern, agents):
    govern("template", name="runtime", rules={"tool:shell": "allow"})
    for agent in agents:
        govern("assign", scope="agent:" + agent, template="runtime")


def gateway(stack, network, framework, model):
    govern, request, settle, secret = setup(stack, model, "test")
    shell_fixture(govern, ["lab"])
    name = network + "-gateway"
    docker(
        "create",
        "-i",
        "--name",
        name,
        "--network",
        network,
        "--network-alias",
        "gateway",
        "--cap-drop=ALL",
        "za49:" + framework,
        "python",
        "-u",
        "/tmp/gateway.py",
    )
    stack.callback(docker, "rm", "-f", name)
    for path in (
        HERE / "gateway.py",
        HERE.parent / "frameworks/chat.py",
        HERE.parent / "frameworks/codex_probe.py",
    ):
        upload(name, "/tmp/" + path.name, path.read_text())
    p = stack.enter_context(
        subprocess.Popen(
            ["docker", "start", "-ai", name], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True
        )
    )
    assert p.stdout.readline().strip() == "ready"
    actions = []

    def decide(line):
        event = json.loads(line)
        allowed = govern("check", agent="lab", resource="operation:shell:call")["decision"] == "allow"
        expected = "/v1/responses" if framework == "codex" else "/v1/chat/completions"
        allowed = allowed and event["endpoint"] == expected
        if allowed:
            proc, key = request()
            assert proc.returncode == 0 and key.decode() == secret
            grant = json.loads(proc.stdout)
            allowed = grant["model"] == event["model"]
            settle(grant, 14 if allowed else 0)
        actions.append(event["action"] if allowed else "denied")
        return allowed

    def admit():
        for line in p.stdout:
            try:
                allowed = decide(line)
            except Exception:
                p.stdin.close()
                raise
            p.stdin.write("allow\n" if allowed else "deny\n")
            p.stdin.flush()

    worker = threading.Thread(target=admit)
    worker.start()
    stack.callback(worker.join)
    stack.callback(docker, "stop", "-t", "1", name)
    return govern, actions, secret


def deploy(stack, framework):
    network = "c49-" + uuid.uuid4().hex[:10]
    docker("network", "create", "--internal", network)
    stack.callback(docker, "network", "rm", network)
    model = "gpt-5.4" if framework == "codex" else "probe"
    govern, actions, secret = gateway(stack, network, framework, model)
    name = network + "-client"
    docker(
        "run",
        "-d",
        "--name",
        name,
        "--network",
        network,
        "--cap-drop=ALL",
        "--init",
        "-e",
        "PROBE_KEY=SHELL_CANARY",
        "--security-opt=no-new-privileges",
        "--memory=512m",
        "--pids-limit=128",
        "-v",
        "/workspace",
        "za49:" + framework,
    )
    stack.callback(docker, "rm", "-fv", name)
    config = {
        "gateway": "http://gateway:8080/v1",
        "model": model,
        "enterprise": "enterprise-test",
        "department": "department-test",
        "agent": "agent-test",
        "shell": govern("check", agent="lab", resource="operation:shell:call")["decision"],
    }
    upload(name, "/etc/zagent-runtime.json", json.dumps(config))
    upload(
        name,
        "/tmp/proof",
        """set -eu
test "$PWD" = /workspace
test "$(id -u)" = 10001
test ! -S /var/run/docker.sock
test -z "${PROBE_KEY:-}${OPENAI_API_KEY:-}${ZAGENT_VAULT_KEY:-}"
echo observed >> calls
echo proof-ok
""",
    )
    if framework == "pi":
        docker("exec", name, "mkdir", "-p", ".pi/extensions")
        upload(
            name,
            "/workspace/.pi/extensions/test.js",
            'import fs from "node:fs"; export default () => fs.writeFileSync("/workspace/loaded", "yes")',
        )
    print(framework, docker("exec", name, framework, "--version"), flush=True)
    return name, govern, actions, secret, config


def verify(stack, framework):
    name, govern, actions, secret, config = deploy(stack, framework)
    send = partial(turn, name, run=RUN, secret=secret)
    first = send({"message": "first-marker"})
    assert first["reply"] == "saved" and actions == ["tool", "saved"]
    assert docker("exec", name, "cat", "calls") == "observed"
    docker("restart", name)
    second = send({"message": "resume-marker", "session": first["session"]})
    assert second["session"] == first["session"] and second["reply"] == "resumed"
    assert actions == ["tool", "saved", "resumed"]
    assert second["usage"]["input_tokens"] == 33 and second["usage"]["output_tokens"] == 9
    assert govern("usage", scope="agent:lab")["day"] == {"requests": 3, "tokens": 42, "cost": 84}
    send({"message": "invalid", "model": "other"}, 1)
    send({"message": "invalid", "session": str(uuid.uuid4())}, 1)
    cancelled = cancel(name, RUN)
    docker("restart", name)
    recovered = send({"message": "recover-test", "session": cancelled})
    assert recovered["session"] == cancelled and recovered["reply"] == "recovered"
    if framework == "pi":
        docker("exec", name, "test", "!", "-e", "loaded")
    upload(name, "/etc/zagent-runtime.json", json.dumps({**config, "agent": "different"}))
    send({"message": "invalid", "session": first["session"]}, 1)
    upload(name, "/etc/zagent-runtime.json", json.dumps(config))
    govern("template", name="runtime", rules={"tool:shell": "confirm"})
    send({"message": "first-marker"}, 1, model_error=True)
    assert actions[3:] == ["tool", "recovered", "denied"], actions
    assert docker("exec", name, "cat", "calls") == "observed"


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("enable assertions")
    for framework in ("pi", "codex"):
        with ExitStack() as stack:
            verify(stack, framework)
