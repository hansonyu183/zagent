"""Forward one sandbox's Freehand request to its own offline llama.cpp."""
import subprocess
import time
from contextlib import closing
from http.client import HTTPConnection
from http.server import BaseHTTPRequestHandler

from loopback import serve


class LocalModel(BaseHTTPRequestHandler):
    def do_POST(self):
        assert self.path == "/v1/chat/completions"
        body = self.rfile.read(int(self.headers["Content-Length"]))
        while model.poll() is None:
            try:
                with closing(HTTPConnection("127.0.0.1", 8080)) as conn:
                    conn.request("GET", "/health")
                    if conn.getresponse().status == 200:
                        break
            except ConnectionRefusedError:
                pass
            time.sleep(.05)
        else:
            raise RuntimeError("model unavailable")
        with closing(HTTPConnection("127.0.0.1", 8080, timeout=45)) as conn:
            conn.request("POST", self.path, body, {"Content-Type": "application/json"})
            response = conn.getresponse()
            self.send_response(response.status)
            self.send_header("Content-Type", response.getheader("Content-Type"))
            self.end_headers()
            while data := response.read1():
                self.wfile.write(data)


with subprocess.Popen(["/app/loader", "--library-path", "/app", "/app/llama-server",
                       "-m", "/model.gguf", "--alias", "probe", "--port", "8080",
                       "--metrics", "-c", "4096", "-np", "1", "-t", "1", "-tb", "1",
                       "--jinja", "--no-warmup", "--temp", "0", "--seed", "1"]) as model:
    try:
        serve(LocalModel)
    finally:
        model.terminate()
