"""Disposable, single-client test gateway. Never run on a shared network."""

import json
import sys
import urllib.request
from http.server import HTTPServer

from chat import Chat

MODEL = sys.argv[1]
KEY = sys.stdin.readline().strip()
URL = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1/chat/completions"


class Gateway(Chat):
    def do_POST(self):
        data = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if self.path != "/v1/chat/completions" or data.get("model") != MODEL or self.headers.get("X-Agent"):
            print(
                "deny",
                self.headers.get("X-Test", "unknown"),
                "identity" if self.headers.get("X-Agent") else "model",
                flush=True,
            )
            self.send_error(403)
            return
        if MODEL != "probe":
            if self.server.used or data.get("max_tokens") != 256:
                self.send_error(403)
                return
            self.server.used = True
            req = urllib.request.Request(
                URL,
                json.dumps(data).encode(),
                headers={"Authorization": "Bearer " + KEY, "Content-Type": "application/json"},
            )
            try:
                response = urllib.request.build_opener(urllib.request.ProxyHandler({})).open(
                    req, timeout=35
                )
            except urllib.error.HTTPError as e:
                reason = json.load(e).get("error", {}).get("code")
                print("provider rejection", e.code, reason, file=sys.stderr, flush=True)
                self.send_error(403)
                return
            with response:
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.end_headers()
                for line in response:
                    if line.startswith(b"data: {"):
                        chunk = json.loads(line[6:])
                        if chunk.get("usage"):
                            u = chunk["usage"]
                            print(
                                "provider",
                                chunk.get("model"),
                                u["prompt_tokens"],
                                u["completion_tokens"],
                                u.get("cost"),
                                flush=True,
                            )
                    self.wfile.write(line)
            return
        messages = data["messages"]
        body = json.dumps(messages)
        assert body.index("enterprise-test") < body.index("department-test") < body.index("agent-test")
        assert data["max_tokens"] == 256
        command = None
        if "recover-test" in body:
            assert "interrupted by the user" in body
            self.stream(None, "recovered", cost=0.001)
            return
        if not any(m["role"] == "tool" for m in messages):
            if "cancel-test" in body:
                command = "touch running; sleep 30; touch late"
            elif "exercise-test" in body:
                assert "Use the `skill-test` skill" in body and "lab-mcp" in body
                command = (
                    "grep -q skill-body .freehand/skills/skill-test/SKILL.md && sh .freehand/skills/skill-test/probe && "
                    "python extension.py script && freehand mcp call lab-mcp probe && "
                    "python extension.py child && echo ok >> receipt"
                )
        elif "resume-test" in body:
            assert "initial-reply" in body
        else:
            assert "mcp-ok" in body
        print("mock", 11, 3, 0.001, flush=True)
        self.stream(command, "resumed" if "resume-test" in body else "initial-reply", cost=0.001)


with HTTPServer(("0.0.0.0", 8080), Gateway) as server:
    server.used = False
    print("ready", flush=True)
    server.serve_forever()
