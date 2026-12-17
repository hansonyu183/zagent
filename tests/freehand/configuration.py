"""Offline Freehand snapshot consumption. Only identity and model come from management."""

import json
import secrets
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.acceptance import RUN, docker, turn, upload
from tests.freehand.linked import AGENTS, OIT, bind
from tests.freehand.quota import governance, management

CAPTURE = """
import subprocess, sys, threading, time
from http.server import HTTPServer
from pathlib import Path
from chat import Chat
from codex_probe import Responses

class Capture(Chat, Responses):
    def do_POST(self):
        data = self.rfile.read(int(self.headers["Content-Length"]))
        if sys.argv[1] != "--inbox":
            Path("/tmp/request").write_bytes(data)
        if sys.argv[1] == "--gate":
            for _ in range(500):
                if Path("/tmp/release").exists():
                    break
                time.sleep(0.02)
            else:
                return self.send_error(504)
        command, self.server.command = self.server.command, None
        reply = "recorded"
        if sys.argv[1] == "--history":
            with Path("/tmp/inputs").open("ab") as log:
                log.write(data + b"\\n")
            if b"history-next" in data:
                reply = "violet-followup"
            elif b"AB-1" in data:
                reply = "violet-original"
            elif b"AB-2" in data:
                reply = "green-original"
            elif b"violet-followup" in data and b"green-original" in data:
                reply = "mixed-purple"
        if sys.argv[1] == "--inbox":
            assert b"cold-marker" in data
            if len(sys.argv) > 2 and sys.argv[2] == "ab":
                assert data.index(b"AB-2") < data.index(b"AB-1")
            if b"hot-marker" in data:
                assert b"recorded" in data
                reply = "continued"
            with Path("/workspace/calls").open("a") as log:
                print(reply, file=log)
        if self.path == "/v1/responses":
            self.respond(command, reply, 1)
        elif self.path == "/v1/chat/completions":
            self.stream(command, reply)
        else:
            self.send_error(404)

Path("/tmp/request").unlink(missing_ok=True)
with HTTPServer(("127.0.0.1", 8080), Capture) as server:
    server.command = None
    if sys.argv[1] in ("--tool", "--inbox"):
        if sys.argv[1] == "--tool":
            server.command = sys.argv[2]
        Path("/tmp/ready").touch()
        server.serve_forever()
    threading.Thread(target=server.serve_forever, daemon=True).start()
    sys.exit(subprocess.call(sys.argv[2:] if sys.argv[1] in ("--gate", "--history") else sys.argv[1:]))
"""


def upload_capture(name, directory):
    for script in ("chat.py", "codex_probe.py"):
        upload(name, directory + "/" + script, (Path("tests/frameworks") / script).read_text())
    upload(name, directory + "/capture.py", CAPTURE)


def offline_sandbox(stack, image, *, agent=None, cold_command=()):
    owner = ["--name", "zagent-" + agent, "--label", "com.zagent.agent=" + agent] if agent else []
    name = docker(
        *(["create"] if cold_command else ["run", "-d"]),
        *owner, "--network=none", "--cap-drop=ALL", "--security-opt=no-new-privileges", image, *cold_command
    )
    stack.callback(docker, "rm", "-f", name)
    upload_capture(name, "/tmp")
    return name


def configuration_fixture(stack, *, bot_owner="alice"):
    root, env = management(stack, OIT_URL=OIT)
    govern = governance(root, env)
    if bot_owner != "alice":
        govern("create", id=bot_owner, kind="user")
    bind(stack, root, env, govern, bot_owner=bot_owner)
    govern("department", agent="alice", department="sales")
    govern("key", id="local", account="test", provider="script", secret=secrets.token_hex(16))
    profiles = {row["id"]: row for row in govern("agents")}
    assert profiles["alice"]["department"] == "sales" and profiles["bot"]["department"] == "company"
    return govern, profiles


def assert_instructions(snapshot, prompt):
    assert "\n\n".join(snapshot[k] for k in ("enterprise", "department", "agent")) in prompt
    assert prompt.count("部门指令-") == prompt.count("个人指令-") == 1


def verify(stack, govern, profile, limit):
    agent = profile["id"]
    name = offline_sandbox(stack, "za40:config")
    assert profile["enabled"]
    snapshot = {
        "enterprise": "公司指令",
        "department": "部门指令-" + profile["department"],
        "agent": "个人指令-" + agent,
        "native": {"max_output_tokens": limit},
        "gateway": "http://127.0.0.1:8080/v1",
    }

    def publish():
        upload(name, "/etc/zagent-freehand.json", json.dumps(snapshot))

    def check(model):
        (row,) = [row for row in govern("models") if row["agent"] == agent]
        snapshot["model"] = row["model"]
        publish()
        result = turn(name, {"message": "配置探测"}, run=["python", "/tmp/capture.py", *RUN])
        body = json.loads(docker("exec", name, "cat", "/tmp/request"))
        assert body["model"] == model
        assert body["max_tokens"] == snapshot["native"]["max_output_tokens"]
        prompt = "\n".join(m["content"] for m in body["messages"] if isinstance(m["content"], str))
        assert_instructions(snapshot, prompt)
        return result["session"]

    session = check("probe-" + agent)
    snapshot["department"] += "-新版"
    publish()
    turn(name, {"message": "旧会话", "session": session}, 1)
    snapshot["native"]["max_output_tokens"] += 1
    govern("model", agent=agent, model="new-" + agent, key="local", rate=2)
    check("new-" + agent)
    snapshot["native"]["model"] = "override"
    publish()
    turn(name, {"message": "越权覆盖"}, 1)
    print(profile["kind"], agent, "snapshot verified")


if __name__ == "__main__":
    with ExitStack() as stack:
        govern, profiles = configuration_fixture(stack)
        for agent in AGENTS:
            govern("model", agent=agent, model="probe-" + agent, key="local", rate=2)
        verify(stack, govern, profiles["alice"], 256)
        verify(stack, govern, profiles["bot"], 512)
