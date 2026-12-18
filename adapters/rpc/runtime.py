"""One private channel turn. The image selects the RPC peer, never the message."""

import fcntl
import hashlib
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import threading
import uuid
from pathlib import Path
from urllib.parse import urlsplit

ROOT = Path("/workspace")


def emit(kind, **data):
    print(json.dumps({"type": kind, **data}, ensure_ascii=False), flush=True)


def audit(kind, **data):
    print(json.dumps({"event": kind, **data}), file=sys.stderr, flush=True)


class Peer:
    def __init__(self, proc):
        self.proc = proc

    def send(self, **message):
        self.proc.stdin.write(json.dumps(message) + "\n")
        self.proc.stdin.flush()

    def read(self):
        event = json.loads(self.proc.stdout.readline())
        if "error" in event or event.get("success") is False:
            raise ValueError
        return event

    def rpc(self, method, **params):
        self.send(id=method, method=method, params=params)
        while True:
            event = self.read()
            if event.get("id") == method:
                return event["result"]


def codex(peer, config, instructions, sid, load):
    peer.rpc("initialize", clientInfo={"name": "zagent", "version": "1"})
    peer.send(method="initialized")
    options = {
        "cwd": str(ROOT),
        "model": config["model"],
        "modelProvider": "assigned",
        "approvalPolicy": "never",
        "sandbox": "workspace-write",
        "developerInstructions": instructions,
    }
    if sid:
        data = peer.rpc("thread/resume", threadId=sid, **options)
    else:
        data = peer.rpc("thread/start", ephemeral=load, **options)
    if (
        data["model"] != options["model"]
        or data["modelProvider"] != options["modelProvider"]
        or data["approvalPolicy"] != options["approvalPolicy"]
        or data["sandbox"]["type"] != "workspaceWrite"
        or data["sandbox"]["networkAccess"] is not False
    ):
        raise ValueError
    return data["thread"]["id"]


def watch_control():
    # The trusted host keeps stdin open. EOF alone is not a cancellation.
    if os.read(sys.stdin.fileno(), 1) == b"\x03":
        os.kill(os.getpid(), signal.SIGINT)


def codex_turn(peer, sid, message):
    turn = peer.rpc(
        "turn/start",
        threadId=sid,
        sandboxPolicy={"type": "externalSandbox", "networkAccess": "restricted"},
        input=[{"type": "text", "text": message}],
    )["turn"]["id"]

    def cancel(*_):
        peer.send(id="interrupt", method="turn/interrupt", params={"threadId": sid, "turnId": turn})

    signal.signal(signal.SIGINT, cancel)
    signal.signal(signal.SIGTERM, cancel)
    threading.Thread(target=watch_control, daemon=True).start()
    emit("model_call")
    reply = []
    usage = None
    while True:
        event = peer.read()
        method = event.get("method")
        params = event.get("params", {})
        if "id" in event and method:
            # Never authorize a server-initiated permission request.
            peer.send(id=event["id"], error={"code": -32601, "message": "unsupported"})
        if params.get("threadId") != sid:
            continue
        if method == "item/agentMessage/delta":
            emit("text", delta=params["delta"])
        elif method in ("item/started", "item/completed"):
            item = params["item"]
            if item["type"] in ("commandExecution", "mcpToolCall", "fileChange"):
                progress("tool_start" if method == "item/started" else "tool_end", sid)
            elif item["type"] == "agentMessage" and method == "item/completed":
                reply.append(item["text"])
        elif method == "thread/tokenUsage/updated":
            total = params["tokenUsage"]["total"]
            usage = {
                "input_tokens": total["inputTokens"],
                "output_tokens": total["outputTokens"],
                "cached_tokens": total["cachedInputTokens"],
            }
        elif method == "turn/completed" and params["turn"]["id"] == turn:
            status = params["turn"]["status"]
            if status == "interrupted":
                return None
            if status != "completed" or not reply or not usage:
                raise ValueError
            return "\n".join(reply), usage


def pi_turn(peer, sid, message):
    def cancel(*_):
        peer.send(type="abort")

    signal.signal(signal.SIGINT, cancel)
    signal.signal(signal.SIGTERM, cancel)
    peer.send(type="prompt", message=message)
    threading.Thread(target=watch_control, daemon=True).start()
    reply = []
    while True:
        event = peer.read()
        kind = event["type"]
        if (
            kind == "response"
            and event["command"] == "prompt"
            and event["data"]["disposition"] != "started"
        ):
            raise ValueError
        if kind == "message_start" and event["message"]["role"] == "assistant":
            emit("model_call")
        elif kind == "message_update":
            change = event["assistantMessageEvent"]
            if change["type"] == "text_delta":
                emit("text", delta=change["delta"])
        elif kind in ("tool_execution_start", "tool_execution_end"):
            progress("tool_start" if kind == "tool_execution_start" else "tool_end", sid)
        elif kind == "message_end" and event["message"]["role"] == "assistant":
            m = event["message"]
            if m["stopReason"] == "stop":
                reply = [part["text"] for part in m["content"] if part["type"] == "text"]
        elif kind == "agent_settled":
            if event["aborted"]:
                return None
            if not reply:
                raise ValueError
            peer.send(type="get_session_stats")
            tokens = peer.read()["data"]["tokens"]
            return "".join(reply), {
                "input_tokens": tokens["input"] + tokens["cacheRead"] + tokens["cacheWrite"],
                "output_tokens": tokens["output"],
                "cached_tokens": tokens["cacheRead"],
            }


def progress(kind, sid):
    emit(kind)
    audit(kind, session=sid)


def snapshot_digest(config):
    return hashlib.sha256(json.dumps(config, sort_keys=True).encode()).hexdigest()


def launch(config, instructions, sid, load, digest):
    home = ROOT / (".zagent-" + FRAMEWORK) / digest
    home.mkdir(parents=True, exist_ok=True)
    env = {"HOME": str(home), "PATH": "/opt/runtime/bin:/usr/local/bin:/usr/bin:/bin"}
    if config["gateway"].startswith("https://"):
        env["HTTPS_PROXY"] = "http://127.0.0.1:3128"
        if FRAMEWORK == "pi":
            env.update(NODE_USE_ENV_PROXY="1", NODE_USE_SYSTEM_CA="1")
        else:
            env["CODEX_CA_CERTIFICATE"] = "/etc/ssl/certs/ca-certificates.crt"
    if FRAMEWORK == "codex":
        env["CODEX_HOME"] = str(home)
        (home / "config.toml").write_text(f"""[model_providers.assigned]
name = "assigned"
base_url = {json.dumps(config["gateway"])}
wire_api = "responses"
request_max_retries = 0
stream_max_retries = 0
[features]
plugins = false
multi_agent = false
multi_agent_v2 = false
shell_snapshot = false
""")
        args = ["codex", "app-server"]
    else:
        agent = home / ".pi/agent"
        agent.mkdir(parents=True, exist_ok=True)
        (agent / "settings.json").write_text(json.dumps({"retry": {"enabled": False}}))
        provider = {
            "baseUrl": config["gateway"],
            "api": "openai-completions",
            "apiKey": "unused",
            "models": [{"id": config["model"]}],
        }
        (agent / "models.json").write_text(json.dumps({"providers": {"assigned": provider}}))
        args = [
            "pi",
            "--offline",
            "--mode",
            "rpc",
            "--no-extensions",
            "--no-mcp",
            "--no-skills",
            "--no-prompt-templates",
            "--no-context-files",
            "--no-approve",
            "--tools",
            "bash",
            "--model",
            "assigned/" + config["model"],
            "--append-system-prompt",
            instructions,
        ]
        if sid:
            args += ["--session", sid]
    version = None
    if load:
        version = subprocess.check_output(
            [FRAMEWORK, "--version"], env=env, text=True, stderr=subprocess.DEVNULL
        ).strip().removeprefix("codex-cli ")
        if not version:
            raise ValueError
    return version, subprocess.Popen(
        args,
        cwd=ROOT,
        env=env,
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL,
        text=True,
    )


def unique_object(pairs):
    obj = dict(pairs)
    if len(obj) != len(pairs):
        raise ValueError
    return obj


def configuration(raw):
    config = json.loads(raw, object_pairs_hook=unique_object)
    layers = ("enterprise", "department", "agent")
    if config.keys() != {*layers, "shell", "model", "gateway"}:
        raise ValueError
    model = config["model"]
    if config["shell"] != "allow" or not model.strip() or not model.isprintable():
        raise ValueError
    instructions = "\n\n".join(config[k] for k in layers)
    if b"\0" in instructions.encode():
        raise ValueError
    gateway = config["gateway"]
    if (
        not re.fullmatch(r"https?://(?:[a-zA-Z0-9._-]+|\[[a-fA-F0-9:.]+\])(?::[0-9]+)?(?:/v1)?/?", gateway)
        or urlsplit(gateway).port == 0
    ):
        raise ValueError
    return config, instructions


def installed():
    return configuration(Path("/etc/zagent-runtime.json").read_text())


def probe():
    if not shutil.which(FRAMEWORK):
        raise ValueError
    config, _ = installed()
    print(snapshot_digest(config))


def run(load):
    sid = None
    if not load:
        request = json.loads(sys.stdin.readline())
        if request.keys() - {"session", "message"} or not request["message"].strip():
            raise ValueError
        sid = request.get("session")
        if "session" in request and str(uuid.UUID(sid)) != sid:
            raise ValueError
    config, instructions = installed()
    digest = snapshot_digest(config)
    version, proc = launch(config, instructions, sid, load, digest)
    with proc:
        peer = Peer(proc)
        try:
            if FRAMEWORK == "codex":
                actual = codex(peer, config, instructions, sid, load)
                turn = codex_turn
            else:
                peer.send(type="get_state")
                state = peer.read()["data"]
                model = state["model"]
                if (
                    model["id"] != config["model"]
                    or model["provider"] != "assigned"
                    or model["api"] != "openai-completions"
                    or model["baseUrl"] != config["gateway"]
                ):
                    raise ValueError
                actual = state["sessionId"]
                turn = pi_turn
            if load:
                emit("configuration", framework=FRAMEWORK, frameworkVersion=version,
                     model=config["model"], digest=digest, valid=True, loaded=True)
                return 0
            if sid and actual != sid:
                raise ValueError
            emit("session", session=actual, resumed=bool(sid), pid=os.getpid())
            audit("running", session=actual, framework=FRAMEWORK)
            result = turn(peer, actual, request["message"])
        finally:
            proc.stdin.close()
            try:
                proc.wait(timeout=3)
            except subprocess.TimeoutExpired:
                proc.kill()
    if result is None:
        audit("cancelled", session=actual)
        emit("cancelled", session=actual)
        return 130
    reply, usage = result
    usage["cost_usd"] = None
    audit("completed", session=actual, model=config["model"], usage=usage)
    emit("completed", session=actual, reply=reply, usage=usage)
    return 0


if __name__ == "__main__":
    try:
        args = sys.argv[1:]
        if args and args[0] == "--validate":
            _, model, gateway = args
            config, _ = configuration(sys.stdin.read())
            if config["model"] != model or config["gateway"] != gateway or not gateway.startswith("https://"):
                raise ValueError
            emit("configuration", valid=True, loaded=False, digest=snapshot_digest(config))
            sys.exit(0)
        FRAMEWORK = Path("/opt/runtime/framework").read_text().strip()
        if FRAMEWORK not in ("codex", "pi"):
            raise ValueError
        path = ROOT / ".runtime.lock"
        if args == ["--probe"]:
            if path.exists():
                with path.open("rb") as lock:
                    fcntl.flock(lock, fcntl.LOCK_SH | fcntl.LOCK_NB)
                    probe()
            else:
                probe()
            sys.exit(0)
        if args and args != ["--load"]:
            raise ValueError
        with path.open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            sys.exit(run(bool(args)))
    except (subprocess.CalledProcessError, OSError, ValueError, KeyError, TypeError, AttributeError):
        if sys.argv[1:]:
            emit("configuration", valid=False, loaded=False)
        else:
            audit("failed")
            emit("failed")
        sys.exit(1)
