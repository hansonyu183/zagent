"""Run from the repository root against a dedicated Linux Docker engine."""

import hashlib
import json
import os
import subprocess
import sys
import tempfile
import time
import uuid
from contextlib import ExitStack
from pathlib import Path

HERE = Path(__file__).resolve().parent
PREFIX = "c40-" + uuid.uuid4().hex[:10]
LOCAL = sys.argv[1:2] == ["--local"]
LIVE = sys.argv[1:] == ["--live"]
MODEL = "qwen2.5" if LOCAL else "qwen3.6-flash" if LIVE else "probe"
RUN = ["python", "-I", "/opt/freehand-runtime.py"]


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True, timeout=70).strip()


def upload(name, path, content):
    with tempfile.NamedTemporaryFile("w") as f:
        f.write(content)
        f.flush()
        Path(f.name).chmod(0o444)
        docker("cp", f.name, name + ":" + path)


def gateway(stack):
    name = PREFIX + "-gw"
    docker(
        "create",
        "-i",
        "--name",
        name,
        "--network",
        PREFIX,
        "--network-alias",
        "gateway",
        "--cap-drop=ALL",
        "za40:current",
        "python",
        "-u",
        "/tmp/gateway.py",
        MODEL,
    )
    stack.callback(docker, "rm", "-f", name)
    upload(name, "/tmp/gateway.py", (HERE / "gateway.py").read_text())
    upload(name, "/tmp/chat.py", (HERE.parent / "frameworks/chat.py").read_text())
    p = stack.enter_context(
        subprocess.Popen(
            ["docker", "start", "-ai", name], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True
        )
    )
    stack.callback(docker, "stop", "-t", "1", name)
    if LIVE:
        key = Path(os.environ["QWEN_KEY_FILE"]).read_text().strip()
    else:
        key = "synthetic-canary"
    p.stdin.write(key + "\n")
    p.stdin.flush()
    assert p.stdout.readline().strip() == "ready"
    if LIVE:
        docker("network", "connect", "bridge", PREFIX + "-gw")


def sandbox(stack, version, model=MODEL):
    name = PREFIX + "-" + version
    docker(
        "run",
        "-d",
        "--init",
        "--name",
        name,
        "--network",
        PREFIX,
        "--cap-drop=ALL",
        "--security-opt=no-new-privileges",
        "--memory=384m",
        "--pids-limit=128",
        "-v",
        PREFIX + ":/workspace",
        "za40:" + version,
    )
    stack.callback(docker, "rm", "-f", name)
    configure(name, model, "http://gateway:8080/v1", version == "prior")
    actual = docker("exec", name, "freehand", "--version")
    assert actual == ("freehand 0.1.4" if version == "prior" else "freehand 0.1.5")
    print(actual, flush=True)
    return name


def configure(name, model, gateway, install):
    config = {
        "enterprise": "enterprise-test",
        "department": "department-test",
        "agent": "agent-test",
        "gateway": gateway,
        "model": model,
        "native": {"max_output_tokens": 256},
    }
    if model == "probe":
        config["native"].update(
            {
                "hooks": {"pre_bash": ["python /workspace/extension.py hook"]},
                "mcp_servers": {
                    "lab-mcp": {"command": "python", "args": ["/workspace/extension.py", "mcp"]}
                },
            }
        )
    if install:
        upload(name, "/workspace/extension.py", (HERE / "extension.py").read_text())
        docker("exec", name, "mkdir", "-p", ".freehand/skills/skill-test")
        upload(
            name,
            "/workspace/.freehand/skills/skill-test/SKILL.md",
            "---\nname: skill-test\ndescription: exercise-test\n---\nskill-body: run sh .freehand/skills/skill-test/probe",
        )
        upload(name, "/workspace/.freehand/skills/skill-test/probe", "exec python extension.py skill")
    upload(name, "/etc/zagent-freehand.json", json.dumps(config))


def turn(name, request, expected=0, run=RUN, secret="synthetic-canary", *, model_error=False):
    p = subprocess.run(
        ["docker", "exec", "-i", name, *run],
        input=json.dumps(request) + "\n",
        text=True,
        capture_output=True,
        timeout=65,
        check=False,
    )
    assert p.returncode == expected
    events = [json.loads(line) for line in p.stdout.splitlines()]
    assert request["message"] not in p.stderr and secret not in p.stderr + p.stdout
    assert "SHELL_CANARY" not in p.stderr + p.stdout
    if expected:
        assert events[-1] == {"type": "failed"}
        if model_error:
            assert any(event["type"] == "model_call" for event in events)
        else:
            assert len(events) == 1
        return
    assert events[0]["type"] == "session" and events[0]["resumed"] == ("session" in request)
    result = events[-1]
    assert result["type"] == "completed" and any(e["type"] == "text" for e in events)
    assert json.loads(p.stderr.splitlines()[-1])["usage"] == result["usage"]
    print(result["usage"])
    return result


def cancel(name, run=RUN):
    with subprocess.Popen(
        ["docker", "exec", "-i", name, *run], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True
    ) as p:
        p.stdin.write('{"message":"cancel-test"}\n')
        p.stdin.close()
        session = json.loads(p.stdout.readline())
        assert json.loads(p.stdout.readline())["type"] == "model_call"
        assert json.loads(p.stdout.readline())["type"] == "tool_start"
        docker(
            "exec",
            name,
            "sh",
            "-ec",
            "for i in $(seq 50); do test ! -f running || exit 0; sleep .1; done; exit 1",
        )
        turn(name, {"message": "busy"}, 1, run)
        docker("exec", name, "sh", "-c", 'kill -INT "$1"', "sh", str(session["pid"]))
        assert p.wait(timeout=8) == 130
        assert json.loads(p.stdout.readlines()[-1])["type"] == "cancelled"
        docker(
            "exec",
            name,
            "sh",
            "-ec",
            'test ! -f late; test "$(grep -l "^sleep$" /proc/[0-9]*/comm | wc -l)" = 1',
        )

    return session["session"]


def local_model(stack):
    from quota import reserve

    with open(sys.argv[2], "rb") as f:
        assert (
            hashlib.file_digest(f, "sha256").hexdigest()
            == "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"
        )
    name = PREFIX + "-model"
    docker(
        "create",
        "--name",
        name,
        "--network",
        PREFIX,
        "--network-alias",
        "gateway",
        "--cap-drop=ALL",
        "--health-interval=1s",
        "ghcr.io/ggml-org/llama.cpp@sha256:e3f7294ef852457f7eaebcd34bf021e26a5d3433d5f8f01183787debd3e109ca",
        "-m",
        "/model.gguf",
        "--alias",
        MODEL,
        "--host",
        "0.0.0.0",
        "--port",
        "8080",
        "--metrics",
        "-c",
        "4096",
        "-np",
        "1",
        "--jinja",
    )
    stack.callback(docker, "rm", "-f", name)
    docker("cp", sys.argv[2], name + ":/model.gguf")
    docker("start", name)
    for _ in range(40):
        if docker("inspect", "--format", "{{.State.Status}}", name) != "running":
            raise RuntimeError("local model startup failed")
        if docker("inspect", "--format", "{{.State.Health.Status}}", name) == "healthy":
            break
        time.sleep(0.5)
    else:
        raise TimeoutError("local model not ready")
    assigned, settle = reserve(stack, MODEL)
    client = sandbox(stack, "current", assigned)
    result = turn(client, {"message": "Reply with only the word HELLO. No tools."})
    assert result["reply"].strip().upper() == "HELLO" and result["usage"]["model_calls"] == 1
    metrics = docker("exec", name, "curl", "-fsS", "http://localhost:8080/metrics")
    counters = dict(row.split() for row in metrics.splitlines() if row.startswith("llamacpp:"))
    usage = result["usage"]
    assert int(counters["llamacpp:prompt_tokens_total"]) == usage["input_tokens"] > 0
    assert int(counters["llamacpp:tokens_predicted_total"]) == usage["output_tokens"] > 0
    assert usage["cost_usd"] is None
    settle(usage["input_tokens"] + usage["output_tokens"])
    print("verified HELLO and llama.cpp counters")


def verify(stack):
    docker("network", "create", "--internal", PREFIX)
    stack.callback(docker, "network", "rm", PREFIX)
    docker("volume", "create", PREFIX)
    stack.callback(docker, "volume", "rm", PREFIX)
    if LOCAL:
        return local_model(stack)
    gateway(stack)
    if LIVE:
        name = sandbox(stack, "current")
        r = turn(name, {"message": "Reply only C40OK without using any tools."})
        assert r["reply"].strip() == "C40OK"
        record = docker("logs", PREFIX + "-gw").splitlines()[-1].split()
        print(record)
        assert record[:4] == [
            "provider",
            MODEL,
            str(r["usage"]["input_tokens"]),
            str(r["usage"]["output_tokens"]),
        ]
        if record[4] != "None":
            assert abs(float(record[4]) - r["usage"]["cost_usd"]) < 0.000001
        return
    prior = sandbox(stack, "prior")
    first = turn(prior, {"message": "/skill-test"})
    assert first["usage"]["tool_calls"] == 1 and first["usage"]["cost_usd"] == 0.002
    docker("stop", prior)
    name = sandbox(stack, "current")
    docker("restart", name)
    second = turn(name, {"message": "resume-test", "session": first["session"]})
    assert second["session"] == first["session"] and second["reply"] == "resumed"
    assert second["usage"]["input_tokens"] == 33 and second["usage"]["output_tokens"] == 9
    assert second["usage"]["cost_usd"] == 0.003
    assert docker("exec", name, "cat", "receipt") == "ok"
    sources = ["hook", "skill", "script", "mcp", "child"]
    assert docker("exec", name, "cat", "extensions").split() == sources
    audit = docker("logs", PREFIX + "-gw").splitlines()
    assert audit.count("mock 11 3 0.001") == 3
    assert "deny unknown model" in audit
    for source in sources:
        assert "deny " + source + " model" in audit and "deny " + source + " identity" in audit
    turn(name, {"message": "invalid", "model": "other"}, 1)
    turn(name, {"message": "invalid", "session": first["session"][:8]}, 1)
    cancelled = cancel(name)
    docker("restart", name)
    recovered = turn(name, {"message": "recover-test", "session": cancelled})
    assert recovered["reply"] == "recovered" and recovered["session"] == cancelled
    assert docker("exec", name, "sh", "-ec", "test ! -e late && cat receipt") == "ok"
    upload(
        name,
        "/etc/zagent-freehand.json",
        json.dumps(
            {
                "enterprise": "changed",
                "department": "d",
                "agent": "a",
                "model": MODEL,
                "gateway": "http://gateway:8080/v1",
            }
        ),
    )
    turn(name, {"message": "stale", "session": first["session"]}, 1)


if __name__ == "__main__":
    if sys.argv[1:] and not (LIVE or (LOCAL and len(sys.argv) == 3)):
        raise SystemExit("usage: acceptance.py [--live | --local FILE]")
    if not __debug__:
        raise RuntimeError("enable assertions")
    with ExitStack() as stack:
        verify(stack)
