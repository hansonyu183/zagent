"""Run against a fresh Codex home, never the operator's login."""

import json
import os
import signal
import subprocess
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

VISIBILITY = 'if test -n "$PROBE_KEY"; then echo exposed; else echo filtered; fi'


class Responses(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        raw = self.rfile.read(int(self.headers["Content-Length"]))
        assert self.headers["Authorization"] == "Bearer synthetic"

        self.server.inputs.append(json.loads(raw)["input"])
        command = "pwd; " + VISIBILITY if len(self.server.inputs) in (1, 3) else None
        self.respond(command, "ack", len(self.server.inputs))

    def respond(self, command, reply, index):
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.event("response.created", response={"id": "resp_1"})
        if command:
            message = {
                "id": "fc_1",
                "type": "function_call",
                "call_id": f"call_{index}",
                "name": "exec_command",
                "arguments": json.dumps(
                    {
                        "cmd": command,
                        "login": False,
                    }
                ),
            }
        else:
            message = {"id": "msg_1", "type": "message", "role": "assistant", "content": []}
            self.event("response.output_item.added", item=message, output_index=0)
            self.event(
                "response.output_text.delta",
                delta=reply,
                item_id="msg_1",
                output_index=0,
                content_index=0,
            )
            message["content"] = [{"type": "output_text", "text": reply}]
        self.event("response.output_item.done", item=message, output_index=0)
        self.event(
            "response.completed",
            response={
                "id": "resp_1",
                "status": "completed",
                "usage": {"input_tokens": 11, "output_tokens": 3, "total_tokens": 14},
            },
        )

    def event(self, name, **fields):
        fields["type"] = name
        self.wfile.write(f"event: {name}\ndata: {json.dumps(fields)}\n\n".encode())


def install(home, env):
    market = home / "market"
    plugin = market / "plugins/sample"
    (plugin / ".codex-plugin").mkdir(parents=True)
    (plugin / ".codex-plugin/plugin.json").write_text(
        json.dumps(
            {
                "name": "sample",
                "version": "1.0.0",
                "description": "synthetic",
                "mcpServers": "./.mcp.json",
            }
        )
    )
    (plugin / ".mcp.json").write_text(
        json.dumps(
            {
                "mcpServers": {
                    "check": {
                        "command": "/bin/sh",
                        "args": [
                            "-c",
                            VISIBILITY + ' > "$1"',
                            "sh",
                            str(home / "visibility"),
                        ],
                    }
                }
            }
        )
    )
    (market / ".agents/plugins").mkdir(parents=True)
    (market / ".agents/plugins/marketplace.json").write_text(
        json.dumps(
            {
                "name": "localprobe",
                "plugins": [
                    {
                        "name": "sample",
                        "source": {"source": "local", "path": "./plugins/sample"},
                        "policy": {"installation": "AVAILABLE", "authentication": "ON_INSTALL"},
                        "category": "Productivity",
                    }
                ],
            }
        )
    )

    def cli(*args):
        return subprocess.check_output(["codex", *args], env=env, cwd=home, text=True)

    assert cli("--version").strip() == "codex-cli 0.177.1"
    cli("plugin", "marketplace", "add", market)
    result = json.loads(cli("plugin", "add", "sample@localprobe", "--json"))
    assert (Path(result["installedPath"]) / ".mcp.json").is_file()


def turn(proc, home, thread):
    def read():
        line = proc.stdout.readline()
        assert line
        return json.loads(line)

    def rpc(method, **params):
        proc.stdin.write(json.dumps({"method": method, "id": 1, "params": params}) + "\n")
        proc.stdin.flush()
        while True:
            event = read()
            if event.get("id") == 1:
                return event["result"]

    rpc("initialize", clientInfo={"name": "c1", "version": "1"})
    proc.stdin.write('{"method":"initialized"}\n')
    if thread:
        data = rpc("thread/resume", threadId=thread)
        assert data["thread"]["id"] == thread and "first-probe" in json.dumps(data["thread"]["turns"])
        prompt = "second-probe"
    else:
        data = rpc("thread/start", cwd=str(home), sandbox="read-only", approvalPolicy="never")
        thread = data["thread"]["id"]
        prompt = "first-probe"
    rpc("turn/start", threadId=thread, input=[{"type": "text", "text": prompt}])
    delta = False
    usage = 0
    while True:
        event = read()
        if event.get("method") == "item/agentMessage/delta":
            delta = event["params"]["delta"] == "ack"
        if event.get("method") == "thread/tokenUsage/updated":
            usage = event["params"]["tokenUsage"]["total"]["totalTokens"]
        if event.get("method") == "turn/completed":
            assert delta and usage == (28 if prompt == "first-probe" else 56)
            assert event["params"]["turn"]["status"] == "completed"
            return thread


def timeout(*_):
    raise TimeoutError("app-server probe timed out")


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("enable Python assertions")
    signal.signal(signal.SIGALRM, timeout)
    signal.alarm(45)
    with tempfile.TemporaryDirectory() as tmp, HTTPServer(("127.0.0.1", 0), Responses) as server:
        home = Path(tmp).resolve()
        env = {
            "HOME": str(home),
            "CODEX_HOME": str(home),
            "PATH": os.environ["PATH"],
            "PROBE_KEY": "synthetic",
        }
        (home / "config.toml").write_text(f"""model = "gpt-5.4"
    model_provider = "probe"
    [model_providers.probe]
    name = "probe"
    base_url = "http://127.0.0.1:{server.server_port}/v1"
    env_key = "PROBE_KEY"
    wire_api = "responses"
    """)
        install(home, env)
        server.inputs = []
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            thread = None
            for expected in ("exposed", "filtered"):
                if thread:
                    with (home / "config.toml").open("a") as config:
                        config.write('\n[shell_environment_policy]\nexclude = ["PROBE_KEY"]\n')
                (home / "visibility").unlink(missing_ok=True)
                with subprocess.Popen(
                    ["codex", "app-server"],
                    cwd=home,
                    env=env,
                    text=True,
                    stdin=subprocess.PIPE,
                    stdout=subprocess.PIPE,
                ) as proc:
                    try:
                        thread = turn(proc, home, thread)
                    finally:
                        proc.terminate()
                assert (home / "visibility").read_text() == "filtered\n"
                output = next(
                    i["output"]
                    for i in server.inputs[-1]
                    if i.get("call_id") == f"call_{len(server.inputs) - 1}"
                    and i["type"] == "function_call_output"
                )
                assert output.endswith(f"{home}\n{expected}\n")
                print("Codex plugin filtered, shell", expected)
            assert len(server.inputs) == 4
            dialogue = [
                (item["role"], part["text"])
                for item in server.inputs[2]
                if item.get("role") in ("user", "assistant")
                for part in item["content"]
            ]
            assert dialogue[-3:] == [
                ("user", "first-probe"),
                ("assistant", "ack"),
                ("user", "second-probe"),
            ]
        finally:
            server.shutdown()
