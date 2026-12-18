"""Offline test image only. Terminate the configured HTTPS proxy tunnel locally."""
import json
import ssl
from pathlib import Path
from http.server import HTTPServer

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
        if self.path == "/v1/responses":
            assert b"cold-marker" in data
            return self.respond(None, "continued" if b"hot-marker" in data else "recorded", 1)
        assert self.path == "/v1/chat/completions"
        if Path("/workspace/check-context").exists():
            with open("/workspace/context.calls", "ab") as log:
                log.write(data + b"\n")
            return self.stream(None, "pi-progress")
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
