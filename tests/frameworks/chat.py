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
        self.stream("./receipt" if call else None, "continued" if self.server.resume else "recorded")

    def stream(self, command, reply, cost=None):
        if command:
            delta = {
                "tool_calls": [
                    {
                        "index": 0,
                        "id": "call_probe",
                        "type": "function",
                        "function": {"name": "bash", "arguments": json.dumps({"command": command})},
                    }
                ]
            }
        else:
            delta = {"content": reply}
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        for data, finish in [
            ({"role": "assistant"}, None),
            (delta, None),
            ({}, "tool_calls" if command else "stop"),
        ]:
            chunk = {
                "id": "chatcmpl-test",
                "object": "chat.completion.chunk",
                "model": "probe",
                "choices": [{"index": 0, "delta": data, "finish_reason": finish}],
            }
            if finish:
                chunk["usage"] = {"prompt_tokens": 11, "completion_tokens": 3, "total_tokens": 14}
                if cost is not None:
                    chunk["usage"]["cost"] = cost
            self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())
        self.wfile.write(b"data: [DONE]\n\n")


@contextlib.contextmanager
def endpoint(port, resume):
    with HTTPServer(("127.0.0.1", port), Chat) as server:
        server.requests = []
        server.resume = resume
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            yield server, f"http://127.0.0.1:{server.server_port}/v1"
        finally:
            server.shutdown()


def run_turn(cmd, env, server, marker):
    resume = server.resume
    assert marker.isalnum()
    if not resume:
        tool = Path("receipt")
        tool.write_text(f'#!/bin/sh\necho "$PWD" >> calls-{marker}\necho receipt-{marker}\n')
        tool.chmod(0o755)
    run = subprocess.run(
        cmd + ["-p", "continue" if resume else "run receipt " + marker],
        env=env,
        check=True,
        capture_output=True,
        text=True,
        timeout=30,
    )
    events = [json.loads(line) for line in run.stdout.splitlines()]
    session = events[0]["id"]
    if resume:
        assert session == Path("session").read_text()
    else:
        Path("session").write_text(session)
    turns = 1 if resume else 2
    assert len(server.requests) == turns
    history = server.requests[-1]
    assert any(m["role"] == "user" and "run receipt " + marker in str(m["content"]) for m in history)
    assert any(m["role"] == "tool" and "receipt-" + marker in m["content"] for m in history)
    if resume:
        assert any(m["role"] == "assistant" and m["content"] == "recorded" for m in history)
        assert history[-1]["role"] == "user" and "continue" in str(history[-1]["content"])
    print(cmd[0], "resume" if resume else "start", "tokens", 14 * turns)
    return events


def freehand(marker, resume):
    env = {"HOME": str(Path.cwd()), "PATH": os.environ["PATH"], "PROBE_KEY": "synthetic"}
    with endpoint(18336, resume) as (server, url):
        cmd = ["freehand", "--json"]
        if resume:
            cmd += ["--resume", Path("session").read_text()]
        else:
            cmd += [
                "--provider",
                "openai-chat",
                "--model",
                "probe",
                "--api-base",
                url,
                "--api-key-env",
                "PROBE_KEY",
            ]
        events = run_turn(cmd, env, server, marker)
        if resume:
            server.requests = []
            bad = subprocess.run(
                ["freehand", "--json", "--resume", "missing-c1", "-p", "continue"],
                check=False,
                env=env,
                capture_output=True,
                timeout=15,
            )
            assert bad.returncode != 0 and not server.requests
    assert Path("calls-" + marker).read_text() == str(Path.cwd()) + "\n"
    reply = "continued" if resume else "recorded"
    assert sum(e["type"] == "tool_end" and e["name"] == "bash" for e in events) == int(not resume)
    assert any(e["type"] == "text" and e["delta"] == reply for e in events)
    assert events[0]["resumed"] == resume and events[0]["version"] == "0.1.5"
    result = events[-1]
    assert result["status"] == ("replied" if resume else "done") and result["summary"] == reply
    usage = result["usage"]
    assert usage["input_tokens"] == 11 * (2 + resume) and usage["output_tokens"] == 3 * (2 + resume)
    assert usage["tool_calls"] == 1


def pi_turn(resume):
    home = Path.cwd()
    env = {"HOME": str(home), "PATH": os.environ["PATH"]}
    with endpoint(0, resume) as (server, url):
        agent = home / ".pi/agent"
        agent.mkdir(parents=True, exist_ok=True)
        provider = {
            "baseUrl": url,
            "api": "openai-completions",
            "apiKey": "synthetic",
            "models": [{"id": "probe"}],
        }
        (agent / "models.json").write_text(json.dumps({"providers": {"local": provider}}))
        base = ["pi", "--offline", "--mode", "json", "--model", "local/probe"]
        events = run_turn(
            base + ["--tools", "bash", "--session", str(home / "pi.jsonl")], env, server, "trial"
        )
        if resume:
            server.requests = []
            server.resume = False
            subprocess.run(
                base + ["--no-tools", "--no-session", "-p", "run receipt"],
                env=env,
                capture_output=True,
                check=True,
                timeout=15,
            )
            assert len(server.requests) == 2
            assert "Tool bash not found" in server.requests[-1][-1]["content"]
    assert Path("calls-trial").read_text() == str(home) + "\n"
    turns = 1 if resume else 2
    reply = "continued" if resume else "recorded"
    assert sum(e["type"] == "tool_execution_end" and e["toolName"] == "bash" for e in events) == int(
        not resume
    )
    assert any(
        e["type"] == "message_update" and e["assistantMessageEvent"]["type"] == "text_delta"
        for e in events
    )
    messages = next(e["messages"] for e in events if e["type"] == "agent_end")
    answers = [m for m in messages if m["role"] == "assistant"]
    assert len(answers) == turns and answers[-1]["content"][0]["text"] == reply
    assert all(m["usage"]["totalTokens"] == 14 for m in answers)


def pi():
    with tempfile.TemporaryDirectory() as tmp, contextlib.chdir(tmp):
        assert (
            subprocess.check_output(
                ["pi", "--version"], text=True, env={"HOME": tmp, "PATH": os.environ["PATH"]}
            ).strip()
            == "1.10.0"
        )
        pi_turn(False)
        pi_turn(True)


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("enable Python assertions")
    if sys.argv[1:] == ["pi"]:
        pi()
    elif len(sys.argv) == 4 and sys.argv[1] == "freehand" and Path.cwd() == Path("/workspace"):
        freehand(sys.argv[2], sys.argv[3] == "resume")
    else:
        raise SystemExit("run chat.py pi or use TestFreehand")
