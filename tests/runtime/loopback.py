"""Offline test image only. Terminate the configured HTTPS proxy tunnel locally."""
import json
import re
import ssl
import time
from http.server import HTTPServer
from pathlib import Path

from chat import Chat
from codex_probe import Responses


class Loopback(HTTPServer):
    def get_request(self):
        sock, peer = super().get_request()
        with sock.makefile("rb") as request:
            assert request.readline().startswith(b"CONNECT gateway.test:443 ")
            while request.readline().strip():
                pass
        sock.sendall(b"HTTP/1.1 200 Connection Established\r\n\r\n")
        return tls.wrap_socket(sock, server_side=True), peer


class Gateway(Chat, Responses):
    def do_POST(self):
        data = self.rfile.read(int(self.headers["Content-Length"]))
        if Path("/workspace/check-disclosure").exists():
            codex = self.path == "/v1/responses"
            history = json.loads(data)["input" if codex else "messages"]
            turns = [(m["role"], m["content"]) for m in history if m.get("role") in ("user", "assistant")]
            block = {"type": "input_text" if codex else "text", "text": "violet"}
            expected = [("user", [block])]
            if codex:
                # Codex 0.177.1 prepends a user-role environment block. Only its date varies.
                environment = """<environment_context>
  <cwd>/workspace</cwd>
  <shell>sh</shell>
  <current_date>DATE</current_date>
  <timezone>Etc/UTC</timezone>
  <filesystem><workspace_roots><root>/workspace</root></workspace_roots><permission_profile type="external"><file_system type="external" /></permission_profile></filesystem>
</environment_context>"""
                expected.insert(0, ("user", [{"type": "input_text", "text": environment}]))
                text = turns[0][1][0]["text"]
                turns[0][1][0]["text"] = re.sub(r"<current_date>[0-9]{4}-[0-9]{2}-[0-9]{2}</current_date>",
                                                "<current_date>DATE</current_date>", text)
            clean = not any(mark in data for mark in (b"AB-1", b"followup", b"buyer", b"green"))
            with open("/workspace/disclosure.calls", "a") as log:
                print("color" if clean and turns == expected else "unexpected", file=log)
            if codex:
                return self.respond(None, "received", 1)
            return self.stream(None, "received")
        if Path("/workspace/check-balance").exists():
            body = json.loads(data)
            finance = self.path == "/v1/responses"
            history = body["input" if finance else "messages"]
            stage = "unexpected"
            if finance:
                if all(s in str(history[-1]) for s in ("trial ds_012 S1", "2025-10-01", "2026-01-31")):
                    stage = "scoped"
            else:
                turns = [m for m in history if m["role"] != "system"]
                text = {"type": "text", "text": "ds_012 报表余额合计 10.0000"}
                if turns == [{"role": "user", "content": [text]}]:
                    stage = "total-only"
            with open("/workspace/collab.calls", "a") as log:
                print(stage, file=log)
            if finance:
                return self.respond(None, "S1", 1)
            return self.stream(None, "received")
        if Path("/workspace/check-report").exists():
            # Read the actual inference body. Retain only synthetic field markers.
            matches = re.findall(rb"report49:([a-z-]+):([0-9]+[.][0-9]+)", data)
            phase, amount = matches[0] if len(matches) == 1 else (b"unexpected", b"-")
            fields = [token for token in (b"AB-1", b"worker-private") if token in data]
            with open("/workspace/collab.calls", "ab") as log:
                log.write(b" ".join([phase, amount, *fields]) + b"\n")
            reply = amount.decode() if fields else "received"
            if self.path == "/v1/responses":
                return self.respond(None, reply, 1)
            return self.stream(None, reply)
        if b"collab:" in data:
            # Synthetic trace only. Do not persist the prompt or headers.
            (task, phase, value), = re.findall(rb"collab:([a-z0-9-]+):(work|return):([a-z0-9-]+)", data)
            with open("/workspace/collab.calls", "ab") as log:
                log.write(b" ".join((task, phase, value)) + b"\n")
            if task.endswith(b"-late") and phase == b"work":
                # Hold this inference until the independent observer sees cancellation.
                for _ in range(100):
                    if Path("/workspace/release").exists():
                        break
                    time.sleep(.1)
                else:
                    raise TimeoutError
            reply = "pong-" + task.decode() if phase == b"work" else "received"
            command = "echo $$ > running; sleep 45; touch late" if value == b"interrupt" else None
            if self.path == "/v1/responses":
                return self.respond(command, reply, 1)
            assert self.path == "/v1/chat/completions"
            return self.stream(command, reply)
        if self.path == "/v1/responses":
            assert b"cold-marker" in data
            return self.respond(None, "continued" if b"hot-marker" in data else "recorded", 1)
        assert self.path == "/v1/chat/completions"
        if b"fresh-marker" in data:
            messages = json.loads(data)["messages"]
            assert b"cold-marker" not in data and b"hot-marker" not in data
            block = '<user_instructions path="/workspace/.freehand/AGENTS.md">\nalice-rule-v2\n</user_instructions>'
            assert any(block in m["content"] for m in messages if isinstance(m["content"], str))
            return self.stream(None, "fresh-v2")
        assert b"cold-marker" in data
        self.stream(None, "continued" if b"hot-marker" in data else "recorded")


tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
tls.load_cert_chain("/etc/ssl/certs/ca-certificates.crt", "/opt/test.key")
with Loopback(("127.0.0.1", 3128), Gateway) as server:
    server.serve_forever()
