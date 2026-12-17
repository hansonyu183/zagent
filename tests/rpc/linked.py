"""Only the RPC + governed egress + sandbox tool intersection. Use an isolated engine."""

import json
import subprocess
import time
from contextlib import ExitStack
from functools import partial

from tests.frameworks.codex_probe import Responses
from tests.freehand import linked
from tests.freehand.acceptance import docker, turn, upload
from tests.rpc.acceptance import RUN


class ToolGateway(linked.Gateway, Responses):
    tools = (*linked.Gateway.tools, "tool:shell")

    def simulate(self, request, index):
        assert index < 4
        codex = self.endpoint == "/v1/responses"
        command = None
        reply = ""
        if index in (0, 2):
            command = linked.RECEIPT + (" && echo signed" if index == 0 else " || echo denied")
        else:
            last = request["input" if codex else "messages"][-1]
            reply = "signed" if index == 1 else "denied"
            assert reply in str(last)
        if codex:
            self.respond(command, reply, index)
        else:
            self.stream(command, reply)


class CodexGateway(ToolGateway):
    endpoint = "/v1/responses"
    model = "gpt-5.4"

    def do_GET(self):
        assert self.path.split("?")[0] == "/v1/models"
        self.server.events.append(("catalog", None))
        self.send_error(501)


def cancel_reconnect(cid, request, env, server):
    # Codex keeps reconnecting after a refused CONNECT. Stop only after the host records the denial.
    with ExitStack() as stack:
        proc = stack.enter_context(
            subprocess.Popen(
                ["docker", "exec", "-i", cid, *RUN],
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                text=True,
            )
        )
        stack.callback(proc.kill)
        proc.stdin.write(json.dumps(request) + "\n")
        proc.stdin.close()
        session = json.loads(proc.stdout.readline())
        assert session["session"] == request["session"]
        for _ in range(40):
            if "403" in linked.connections(env, server.agent, server.address):
                break
            time.sleep(0.1)
        else:
            raise TimeoutError("missing egress denial")
        docker("exec", cid, "sh", "-c", 'kill -INT "$1"', "sh", str(session["pid"]))
        assert proc.wait(timeout=8) == 130
        assert json.loads(proc.stdout.readlines()[-1])["type"] == "cancelled"


def verify(cid, target, env, api, server, govern):
    agent = server.agent
    config = {
        "gateway": "https://" + server.address + "/v1",
        "model": server.RequestHandlerClass.model,
        "enterprise": "enterprise-test",
        "department": "department-test",
        "agent": agent,
        "shell": govern("check", agent=agent, resource="operation:shell:call")["decision"],
    }
    upload(cid, "/etc/zagent-runtime.json", json.dumps(config))
    send = partial(turn, cid, run=RUN)
    first = send({"message": "receipt-test"})
    assert first["reply"] == "signed"
    api("/tools", dict(target, action="revoke"), want=204)
    request = {"message": "revoked-test", "session": first["session"]}
    second = send(request)
    assert second["reply"] == "denied" and second["session"] == first["session"]
    linked.check_receipts(cid, env, api, agent, denials=1)
    before = linked.connections(env, agent, server.address)
    expected = [("allow", None)] * 2
    if server.RequestHandlerClass is CodexGateway:
        expected.insert(0, ("catalog", None))
    assert before == ["200"] * len(expected) * 2, before
    govern("template", name=agent, rules={"network": "offline", **server.tool_rules})
    if server.RequestHandlerClass is CodexGateway:
        cancel_reconnect(cid, request, env, server)
    else:
        send(request, 1, model_error=True)
    assert server.events == expected * 2
    usage = govern("usage", scope="agent:" + agent)
    assert usage["concurrent"] == 0 and usage["day"] == {"requests": 4, "tokens": 56, "cost": 112}
    codes = linked.connections(env, agent, server.address)
    assert codes[: len(before)] == before and set(codes[len(before) :]) == {"403"}, codes
    print(agent, "receipt signed -> 403, CONNECT", codes, flush=True)


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("enable assertions")
    for framework, handler in (("pi", ToolGateway), ("codex", CodexGateway)):
        print(framework, flush=True)
        with ExitStack() as stack:
            linked.run(stack, "za49:linked-" + framework, handler, verify)
