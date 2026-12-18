"""Validate a Freehand snapshot on the host, load it or run a private turn in the sandbox."""

import fcntl
import hashlib
import json
import os
import re
import signal
import subprocess
import sys
import threading
from pathlib import Path
from urllib.parse import urlsplit

sys.path.insert(0, "/opt")
import memory

ROOT = Path("/workspace")
HOME = ROOT / ".freehand"
LAYERS = ("enterprise", "department", "agent")
ENV = {
    "HOME": str(ROOT),
    "PATH": "/usr/local/bin:/usr/bin:/bin",
    "GATEWAY_PLACEHOLDER": "unused",
    "HTTPS_PROXY": "http://127.0.0.1:3128",
}


def emit(event, **data):
    print(json.dumps({"type": event, **data}, ensure_ascii=False), flush=True)


def audit(event, **data):
    print(json.dumps({"event": event, **data}), file=sys.stderr, flush=True)


def unique_object(pairs):
    obj = dict(pairs)
    if len(obj) != len(pairs):
        raise ValueError
    return obj


def text(value):
    return isinstance(value, str) and bool(value.strip()) and value.isprintable()


def validate_native(native):
    if native.keys() - {"hooks", "mcp_servers", "bash_timeout_s", "max_output_tokens", "reasoning_effort"}:
        raise ValueError
    for key in ("bash_timeout_s", "max_output_tokens"):
        if key in native and (type(native[key]) is not int or native[key] <= 0):
            raise ValueError
    if "reasoning_effort" in native and native["reasoning_effort"] not in (
        "low",
        "medium",
        "high",
        "xhigh",
        "max",
    ):
        raise ValueError
    for event, commands in native.get("hooks", {}).items():
        if event not in ("on_session_start", "pre_bash", "post_bash", "post_turn"):
            raise ValueError
        if not isinstance(commands, list) or not all(map(text, commands)):
            raise ValueError
    for name, server in native.get("mcp_servers", {}).items():
        if not text(name) or server.keys() - {"command", "args"} or not text(server["command"]):
            raise ValueError
        args = server.get("args", [])
        if not isinstance(args, list) or not all(map(text, args)):
            raise ValueError


def snapshot(raw):
    config = json.loads(raw, object_pairs_hook=unique_object)
    if config.keys() - {*LAYERS, "model", "gateway", "native"} or not text(config["model"]):
        raise ValueError
    gateway = config["gateway"]
    url = urlsplit(gateway)
    if (
        not re.fullmatch(r"https?://(?:[a-zA-Z0-9._-]+|\[[a-fA-F0-9:.]+\])(?::[0-9]+)?(?:/v1)?/?", gateway)
        or url.port == 0
    ):
        raise ValueError
    if any(not isinstance(config[k], str) or "\0" in config[k] for k in LAYERS):
        raise ValueError
    instructions = "\n\n".join(config[k] for k in LAYERS)
    instructions.encode("utf-8")  # Reject lone JSON surrogates before publication.
    if len(instructions) > 40000:  # Freehand context_block truncates longer instructions.
        raise ValueError
    validate_native(config.get("native", {}))
    # Preserve existing session revisions, including JSON separators and ASCII escaping.
    digest = hashlib.sha256(json.dumps(config, sort_keys=True).encode()).hexdigest()
    return config, instructions, digest


def configure():
    config, instructions, digest = snapshot(Path("/etc/zagent-freehand.json").read_text())
    settings = {
        **config.get("native", {}),
        "request_max_retries": 0,
        "stream_max_retries": 0,
        "unbounded_connection_retries": False,
        "provider": "openai-chat",
        "model": config["model"],
        "api_base": config["gateway"],
        "api_key_env": "GATEWAY_PLACEHOLDER",
    }
    (HOME / "AGENTS.md").write_text(instructions)
    (HOME / "config.json").write_text(json.dumps(settings))
    return settings, instructions, digest


def load():
    os.environ.clear()
    os.environ.update(ENV)
    from freehand import __version__, hooks, mcp, session

    settings, instructions, digest = configure()
    effective = session.new_config(ROOT, interactive=False)
    commands = settings.pop("hooks", {})
    servers = settings.pop("mcp_servers", {})
    if any(effective.get(k) != v for k, v in settings.items()):
        raise ValueError
    if mcp.servers(session.load_settings()) != servers:
        raise ValueError
    for event in hooks.EVENTS:
        expected = [cmd.strip() for cmd in commands.get(event, [])]
        if [entry["command"] for entry in hooks.configured(event)] != expected:
            raise ValueError
    block = f'<user_instructions path="{HOME / "AGENTS.md"}">\n{instructions.strip()}\n</user_instructions>'
    if block not in session.context_block(ROOT, project=False):
        raise ValueError
    emit(
        "configuration",
        valid=True,
        loaded=True,
        frameworkVersion=__version__,
        model=effective["model"],
        digest=digest,
    )


def directive_turn(sid, op, args):
    """Native memory directive: no model call, no native session created.

    The session event carries the incoming session id unchanged so platform
    continuity and the pending fence keep working. Seal flags maintained by
    the trusted host hide entries whose source access was revoked. The host
    re-checks the offered refs live before persisting a search reply.
    """
    emit("session", session=sid, resumed=bool(sid), directive=True)
    audit("memory", op=op, session=sid)
    result = memory.dispatch(memory.Memory(), op, args, sid)
    refs = [{"id": e["id"], "content": e["content"]} for e in result.get("entries", [])]
    emit("memory", op=op, result=result, refs=refs)
    emit("completed", reply=result["reply"], usage={}, directive=True)
    return 0


def run():
    request = json.loads(sys.stdin.readline())
    if request.keys() - {"message", "session"} or not request["message"].strip():
        raise ValueError
    sid = request.get("session")
    directive = memory.parse(request["message"])
    if directive:
        return directive_turn(sid, *directive)
    settings, _, revision = configure()
    args = ["freehand", "--json", "-p", "-"]
    if "session" in request:
        if not re.fullmatch(r"\d{8}-\d{6}-[a-f0-9]{6}", sid):
            raise ValueError
        folder = HOME / "sessions" / sid
        if (folder / "revision").read_text() != revision:
            raise ValueError
        saved = json.loads((folder / "config.json").read_text())
        if any(saved.get(k) != settings[k] for k in ("provider", "model", "api_base", "api_key_env")):
            raise ValueError
        args.extend(["--resume", sid])
    with subprocess.Popen(
        args,
        cwd=ROOT,
        env=ENV,
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL,
        text=True,
    ) as child:

        def interrupt(*_):
            child.send_signal(signal.SIGINT)

        def control():
            # Inbox sends ETX on this private pipe only after the session event.
            # EOF (including a disconnected caller) is not a cancellation.
            if os.read(sys.stdin.fileno(), 1) == b"\x03":
                interrupt()

        signal.signal(signal.SIGINT, interrupt)
        signal.signal(signal.SIGTERM, interrupt)
        try:
            child.stdin.write(request["message"])
            child.stdin.close()
            result = None
            for line in child.stdout:
                event = json.loads(line)
                kind = event["type"]
                if kind == "session":
                    if sid and event["id"] != sid:
                        raise ValueError
                    sid = event["id"]
                    folder = HOME / "sessions" / sid
                    if not event["resumed"]:
                        (folder / "revision").write_text(revision)
                    threading.Thread(target=control, daemon=True).start()
                    emit("session", session=sid, pid=os.getpid(), resumed=event["resumed"])
                    audit("running", session=sid, version=event["version"])
                elif kind in ("model_call", "tool_start", "tool_end"):
                    emit(kind)
                    audit(kind, session=sid)
                elif kind == "text":
                    emit("text", delta=event["delta"])
                elif kind == "result":
                    result = event
            code = child.wait()
        finally:
            interrupt()
    if code in (130, -signal.SIGINT):
        audit("cancelled", session=sid)
        emit("cancelled", session=sid)
        return 130
    if (
        code
        or not result
        or result["status"] not in ("done", "replied")
        or result["model"] != settings["model"]
    ):
        raise ValueError
    usage = result["usage"]
    meta = json.loads((folder / ".state/meta.json").read_text())
    if not meta.get("cost_known", True):
        usage["cost_usd"] = None
    audit("completed", session=sid, model=settings["model"], usage=usage)
    emit("completed", session=sid, reply=result["summary"], usage=usage)
    return 0


def main(args):
    if args and args[0] == "--validate":
        _, model, gateway = args
        config, _, digest = snapshot(sys.stdin.read())
        if config["model"] != model or config["gateway"] != gateway or not gateway.startswith("https://"):
            raise ValueError
        emit("configuration", valid=True, loaded=False, digest=digest)
        return 0
    HOME.mkdir(exist_ok=True)
    with (HOME / "runtime.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if not args:
            return run()
        if args != ["--load"]:
            raise ValueError
        load()
        return 0


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        if sys.argv[1:]:
            emit("configuration", valid=False, loaded=False)
        else:
            audit("failed")
            emit("failed")
        sys.exit(1)
