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
        if b"sup.v_ab.by-number" in data or b"nativeAmount" in data:
            returning = b"nativeAmount" in data
            if returning:
                assert all(token in data for token in (b"east", b"AB-1", b"11.25"))
            with open("/workspace/receipt.calls", "a") as log:
                print("return" if returning else "work", file=log)
            return self.stream(None, "received" if returning else "sup.v_ab.by-number")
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
