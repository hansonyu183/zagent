"""Synthetic Chat Completions endpoint for the Freehand and Pi CLI probes."""

import contextlib
import json
import os
import subprocess
import sys
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path


class Chat(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = request["messages"]
        self.server.requests.append(messages)
        call = len(self.server.requests) == 1 and not self.server.resume
        delta = {"content": "continued" if self.server.resume else "recorded"}
        if call:
            delta = {
                "tool_calls": [
                    {
                        "index": 0,
                        "id": "call_probe",
                        "type": "function",
                        "function": {"name": "bash", "arguments": json.dumps({"command": "./receipt"})},
                    }
                ]
            }
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        for data, finish in [
            ({"role": "assistant"}, None),
            (delta, None),
            ({}, "tool_calls" if call else "stop"),
        ]:
            chunk = {
                "id": "chatcmpl-test",
                "object": "chat.completion.chunk",
                "model": "probe",
                "choices": [{"index": 0, "delta": data, "finish_reason": finish}],
            }
            if finish:
                chunk["usage"] = {"prompt_tokens": 11, "completion_tokens": 3, "total_tokens": 14}
            self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())
        self.wfile.write(b"data: [DONE]\n\n")


def check_rejection(framework, env, server):
    server.requests = []
    if framework == "freehand":
        bad = subprocess.run(
            ["freehand", "--json", "--resume", "missing-c1", "-p", "continue"],
            check=False,
            env=env,
            capture_output=True,
            timeout=15,
        )
        assert bad.returncode != 0 and not server.requests
    else:
        server.resume = False
        subprocess.run(
            [
                "pi",
                "--offline",
                "--mode",
                "json",
                "--model",
                "local/probe",
                "--no-tools",
                "--no-session",
                "-p",
                "run receipt",
            ],
            env=env,
            capture_output=True,
            check=True,
            timeout=15,
        )
        assert len(server.requests) == 2
        assert "Tool bash not found" in json.dumps(server.requests[-1])


def probe(framework, marker, resume):
    home = Path.cwd()
    env = {"HOME": str(home), "PATH": os.environ["PATH"], "PROBE_KEY": "synthetic"}
    assert marker.isalnum()
    if not resume:
        tool = Path("receipt")
        tool.write_text(f'#!/bin/sh\necho "$PWD" >> calls-{marker}\necho receipt-{marker}\n')
        tool.chmod(0o755)
    with HTTPServer(("127.0.0.1", 18336 if framework == "freehand" else 0), Chat) as server:
        server.requests = []
        server.resume = resume
        url = f"http://127.0.0.1:{server.server_port}/v1"
        if framework == "freehand":
            cmd = [
                "freehand",
                "--json",
                "--provider",
                "openai-chat",
                "--model",
                "probe",
                "--api-base",
                url,
                "--api-key-env",
                "PROBE_KEY",
            ]
            if resume:
                cmd = ["freehand", "--json", "--resume", Path("session").read_text()]
        else:
            agent = home / ".pi/agent"
            agent.mkdir(parents=True, exist_ok=True)
            provider = {
                "baseUrl": url,
                "api": "openai-completions",
                "apiKey": "synthetic",
                "models": [{"id": "probe"}],
            }
            (agent / "models.json").write_text(json.dumps({"providers": {"local": provider}}))
            cmd = [
                "pi",
                "--offline",
                "--mode",
                "json",
                "--model",
                "local/probe",
                "--tools",
                "bash",
                "--session",
                str(home / "pi.jsonl"),
            ]
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            run = subprocess.run(
                cmd + ["-p", "continue" if resume else "run receipt " + marker],
                check=True,
                env=env,
                capture_output=True,
                text=True,
                timeout=30,
            )
            history_requests = server.requests
            if resume:
                check_rejection(framework, env, server)
        finally:
            server.shutdown()
    events = [json.loads(line) for line in run.stdout.splitlines()]
    session = events[0]["id"]
    if resume:
        assert session == Path("session").read_text()
    else:
        Path("session").write_text(session)
    turns = 1 if resume else 2
    assert len(history_requests) == turns
    history = json.dumps(history_requests[-1])
    assert "run receipt " + marker in history and "receipt-" + marker in history
    if resume:
        assert "recorded" in history and "continue" in history
    assert Path("calls-" + marker).read_text() == str(home) + "\n"
    reply = "continued" if resume else "recorded"
    if framework == "freehand":
        assert sum(e["type"] == "tool_end" and e["name"] == "bash" for e in events) == int(not resume)
        assert any(e["type"] == "text" and e["delta"] == reply for e in events)
        assert events[0]["resumed"] == resume and events[0]["version"] == "0.1.5"
        result = events[-1]
        assert result["status"] == ("replied" if resume else "done") and result["summary"] == reply
        usage = result["usage"]
        assert usage["input_tokens"] == 11 * (2 + resume) and usage["output_tokens"] == 3 * (2 + resume)
        assert usage["tool_calls"] == 1
    else:
        assert sum(
            e["type"] == "tool_execution_end" and e["toolName"] == "bash" for e in events
        ) == int(not resume)
        assert any(
            e["type"] == "message_update" and e["assistantMessageEvent"]["type"] == "text_delta"
            for e in events
        )
        messages = next(e["messages"] for e in events if e["type"] == "agent_end")
        answers = [m for m in messages if m["role"] == "assistant"]
        assert len(answers) == turns and answers[-1]["content"][0]["text"] == reply
        assert all(m["usage"]["totalTokens"] == 14 for m in answers)
    print(framework, "resume" if resume else "start", "tokens", 14 * turns)


def pi():
    with tempfile.TemporaryDirectory() as tmp, contextlib.chdir(tmp):
        assert (
            subprocess.check_output(
                ["pi", "--version"], text=True, env={"HOME": tmp, "PATH": os.environ["PATH"]}
            ).strip()
            == "1.10.0"
        )
        probe("pi", "trial", False)
        probe("pi", "trial", True)


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("enable Python assertions")
    if sys.argv[1:] == ["pi"]:
        pi()
    elif len(sys.argv) == 4 and sys.argv[1] == "freehand" and Path.cwd() == Path("/workspace"):
        probe("freehand", sys.argv[2], sys.argv[3] == "resume")
    else:
        raise SystemExit("run chat.py pi or use TestFreehand")
