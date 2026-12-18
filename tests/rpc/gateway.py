"""Scripted inference only. Permission and quota decisions come from the host."""

import json
import sys
from http.server import HTTPServer

from chat import Chat
from codex_probe import Responses


class Endpoint(Chat, Responses):
    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        is_codex = self.path == "/v1/responses"
        if is_codex:
            names = {tool.get("name", "") for tool in request["tools"]}
            assert not any("agent" in name or name in {"send_input", "wait"} for name in names)
        history = request["input" if is_codex else "messages"]
        body = json.dumps(request)
        assert body.index("enterprise-test") < body.index("department-test") < body.index("agent-test")
        assert "SHELL_CANARY" not in str(self.headers)
        last = history[-1]
        command = None
        if last.get("type") == "function_call_output" or last.get("role") == "tool":
            assert "proof-ok" in str(last)
            reply = "saved"
        elif "resume-marker" in str(last):
            assert "proof-ok" in body and "saved" in body and "first-marker" in body
            reply = "resumed"
        elif "recover-test" in str(last):
            assert "cancel-test" in body
            reply = "recovered"
        elif "cancel-test" in str(last):
            command = "touch running; sleep 30; touch late"
            reply = ""
        else:
            assert "first-marker" in str(last)
            command = "sh /tmp/proof"
            reply = ""
        print(
            json.dumps({"model": request["model"], "endpoint": self.path, "action": reply or "tool"}),
            flush=True,
        )
        if sys.stdin.readline().strip() != "allow":
            self.send_error(403)
            return
        if is_codex:
            self.respond(command, reply, 1)
        else:
            self.stream(command, reply)


with HTTPServer(("0.0.0.0", 8080), Endpoint) as server:
    print("ready", flush=True)
    server.serve_forever()
