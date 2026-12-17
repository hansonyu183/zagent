"""Offline test image only. Terminate the configured HTTPS proxy tunnel locally."""
import ssl
from http.server import HTTPServer

from chat import Chat


class Loopback(HTTPServer):
    def get_request(self):
        sock, peer = super().get_request()
        with sock.makefile("rb") as request:
            assert request.readline().startswith(b"CONNECT gateway.test:443 ")
            while request.readline().strip():
                pass
        sock.sendall(b"HTTP/1.1 200 Connection Established\r\n\r\n")
        return tls.wrap_socket(sock, server_side=True), peer


class Gateway(Chat):
    def do_POST(self):
        data = self.rfile.read(int(self.headers["Content-Length"]))
        assert self.path == "/v1/chat/completions" and b"cold-marker" in data
        self.stream(None, "continued" if b"hot-marker" in data else "recorded")


tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
tls.load_cert_chain("/etc/ssl/certs/ca-certificates.crt", "/opt/test.key")
with Loopback(("127.0.0.1", 3128), Gateway) as server:
    server.serve_forever()
