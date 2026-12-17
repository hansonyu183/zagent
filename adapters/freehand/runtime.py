"""One direct-channel turn in an Agent's sandbox. stdout is private, stderr is operational."""

import fcntl
import hashlib
import json
import os
import re
import signal
import subprocess
import sys
from pathlib import Path

ROOT = Path("/workspace")
HOME = ROOT / ".freehand"


def emit(event, **data):
    print(json.dumps({"type": event, **data}, ensure_ascii=False), flush=True)


def audit(event, **data):
    print(json.dumps({"event": event, **data}), file=sys.stderr, flush=True)


def configure():
    config = json.loads(Path("/etc/zagent-freehand.json").read_text())
    if not config["model"].strip() or not config["gateway"].startswith(("http://", "https://")):
        raise ValueError
    native = config.get("native", {})
    if native.keys() - {"hooks", "mcp_servers", "bash_timeout_s", "max_output_tokens", "reasoning_effort"}:
        raise ValueError
    settings = {
        **native,
        "request_max_retries": 0,
        "stream_max_retries": 0,
        "unbounded_connection_retries": False,
        "provider": "openai-chat",
        "model": config["model"],
        "api_base": config["gateway"],
        "api_key_env": "GATEWAY_PLACEHOLDER",
    }
    instructions = "\n\n".join(config[k] for k in ("enterprise", "department", "agent"))
    (HOME / "AGENTS.md").write_text(instructions)
    (HOME / "config.json").write_text(json.dumps(settings))
    return settings, hashlib.sha256(json.dumps(config, sort_keys=True).encode()).hexdigest()


def run():
    request = json.loads(sys.stdin.readline())
    if request.keys() - {"message", "session"} or not request["message"].strip():
        raise ValueError
    sid = request.get("session")
    settings, revision = configure()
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
    env = {"HOME": str(ROOT), "PATH": "/usr/local/bin:/usr/bin:/bin", "GATEWAY_PLACEHOLDER": "unused"}
    env["HTTPS_PROXY"] = "http://127.0.0.1:3128"
    with subprocess.Popen(
        args,
        cwd=ROOT,
        env=env,
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL,
        text=True,
    ) as child:

        def interrupt(*_):
            child.send_signal(signal.SIGINT)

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


if __name__ == "__main__":
    try:
        HOME.mkdir(exist_ok=True)
        with (HOME / "runtime.lock").open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            sys.exit(run())
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        audit("failed")
        emit("failed")
        sys.exit(1)
