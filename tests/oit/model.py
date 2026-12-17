"""Loopback only. Issue a bash tool call, then echo the actual tool output."""

import json
import shlex
import sys
from http.server import HTTPServer

from chat import Chat


class Model(Chat):
    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        assert self.path == "/v1/chat/completions" and body["model"] == "ab-probe"
        tools = [m for m in body["messages"] if m["role"] == "tool"]
        if not tools:
            if len(sys.argv) == 1:
                command = """echo '{"action":"call","module":"sup","ledger":"west","tool":"sup.v_ab.by-number","number":"AB-1"}' | python -I /opt/tool.py"""
            else:
                command = "printf '%s\\n' " + shlex.quote(sys.argv[1]) + " | python -I /opt/tool.py"
            self.stream(command, None)
        else:
            assert len(tools) == 1
            self.stream(None, tools[0]["content"])


with HTTPServer(("127.0.0.1", 0), Model) as server:
    server.timeout = 15
    print(server.server_port)
    server.handle_request()
    server.handle_request()
