"""Run with an exclusive Docker engine and an isolated synthetic oit-go ledger."""

import hashlib
import json
import os
import secrets
import socket
import ssl
import subprocess
import tempfile
import threading
import time
from collections import Counter
from contextlib import ExitStack
from functools import partial
from http.server import HTTPServer
from pathlib import Path
from urllib.error import URLError
from urllib.request import Request, urlopen

from tests.frameworks.chat import Chat
from tests.freehand.acceptance import configure, docker, turn, upload
from tests.freehand.quota import controls, governance, management
from tests.tools.acceptance import http, verify_receipt

OIT_ADDR = ("127.0.0.1", 18737)
OIT = f"http://{OIT_ADDR[0]}:{OIT_ADDR[1]}"
AGENTS = ("alice", "bot")


def start(stack, env, *args):
    proc = stack.enter_context(subprocess.Popen(args, env=env))
    stack.callback(proc.terminate)
    return proc


def archive_oit(path, rev):
    path.mkdir()
    with subprocess.Popen(["git", "-C", os.environ["OIT_SRC"], "archive", rev], stdout=subprocess.PIPE) as p:
        subprocess.run(["tar", "xf", "-", "-C", path], stdin=p.stdout, check=True)
        assert p.wait() == 0


def sql(env, query):
    return subprocess.check_output(
        ["psql", "-XAt", "-v", "ON_ERROR_STOP=1", "-c", query], env=env, text=True
    ).splitlines()


def bind(stack, root, env, govern, *, bot_owner="alice"):
    source = Path(os.getenv("OIT_SRC", "../oit-go")).resolve()
    print("oit-go", subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=source, text=True).strip())
    subprocess.run(
        ["go", "build", "-mod=readonly", "-o", root / "oit", "./cmd/oit"], cwd=source, check=True
    )
    subprocess.run(["createdb", "ledger"], env=env, check=True)
    subprocess.run(
        [
            "psql",
            "-Xq",
            "-v",
            "ON_ERROR_STOP=1",
            "-d",
            "ledger",
            "-f",
            "tests/management/ledger.sql",
            "-f",
            "tests/management/directory.sql",
        ],
        env=env,
        check=True,
    )
    config = root / "config"
    config.write_text(
        json.dumps(
            {
                "listen": OIT.removeprefix("http://"),
                "ledgers": [
                    {
                        "id": "trial",
                        "driver": "postgres",
                        "schema": "isolated",
                        "dsn": "dbname=ledger sslmode=disable",
                    }
                ],
            }
        )
    )
    # TestConnect requires this fixed port. Never reuse a concurrent fixture.
    with socket.socket() as probe:
        probe.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        probe.bind(OIT_ADDR)
        probe.listen()
    proc = start(stack, env, root / "oit", "-config", config)
    for _ in range(100):
        assert proc.poll() is None
        try:
            with urlopen(OIT + "/healthz", timeout=1):
                break
        except URLError:
            time.sleep(0.05)
    else:
        raise TimeoutError("oit-go unavailable")
    proofs = {}
    for agent, operator in zip(AGENTS, ("worker", "manager"), strict=True):
        req = Request(
            OIT + "/api/v1/_session/signin",
            json.dumps({"operator": operator, "password": "abc123"}).encode(),
            headers={
                "X-OIT-Client": "service",
                "X-OIT-Ledger": "trial",
                "Content-Type": "application/json",
            },
        )
        with urlopen(req) as res:
            proofs["ZA41_" + operator.upper()] = json.load(res)["token"]
        extra = {} if agent == "alice" else {"owner": bot_owner, "department": "company"}
        govern(
            "create",
            id=agent,
            kind="user" if agent == "alice" else "dedicated",
            ledger="trial",
            operator=operator,
            **extra,
        )
    subprocess.run(
        ["go", "test", "-count=1", "-run", "^TestConnect$", "./tests/management"],
        env={**env, **proofs, "HOME": os.environ["HOME"]},
        check=True,
    )
    for agent in AGENTS:
        govern("activate", agent=agent, enabled=True)
    assert sql(
        env, "SELECT agent,operator,state FROM oit_bindings WHERE ledger='trial' ORDER BY agent"
    ) == ["alice|worker|active", "bot|manager|active"]
    assert proc.poll() is None
    print("two bindings active", flush=True)


RECEIPT = r"""printf '%s\n' '{"Action":"call","Tool":"receipt","Input":"linked"}' | python -I /opt/tool.py >> results"""


class Gateway(Chat):
    endpoint = "/v1/chat/completions"
    model = "probe"
    tools = ("tool:receipt",)

    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        request = json.loads(body)
        if self.path != self.endpoint or self.headers.get("X-Agent"):
            self.server.events.append(("identity", self.headers.get("X-Test")))
            self.send_error(403)
            return
        proc, key = self.server.reserve()
        if proc.returncode:
            assert not key
            self.server.events.append((proc.stderr.decode().strip(), None))
            self.send_error(403)
            return
        grant = json.loads(proc.stdout)
        assert key == self.server.secret.encode() and key not in body and grant["key"] == self.server.agent
        if request["model"] != grant["model"]:
            self.server.settle(grant, 0)
            self.server.events.append(("model", self.headers.get("X-Test")))
            self.send_error(403)
            return
        index = self.server.events.count(("allow", None))
        self.server.events.append(("allow", None))
        self.server.settle(grant, 14)
        self.simulate(request, index)

    def simulate(self, request, index):
        messages = request["messages"]
        assert index < 5
        command = None
        if index == 0:
            assert "Use the `skill-test` skill" in str(messages)
            command = "cat .freehand/skills/skill-test/SKILL.md"
        elif index in (2, 4):
            assert "tool-done" in str([m for m in messages if m["role"] == "tool"][-1])
        else:
            command = RECEIPT + (" && " if index == 1 else " || ") + "echo tool-done"
            assert "skill-body: run sh .freehand/skills/skill-test/probe" in str(
                [m for m in messages if m["role"] == "tool"]
            )
            command = (
                "sh .freehand/skills/skill-test/probe && python extension.py script && "
                "freehand mcp call lab-mcp probe && python extension.py child && " + command
            )
        self.stream(command, "recorded")


def gateway(stack, root, env, agent, context, govern, handler):
    reserve, settle = controls(root, env, agent)
    secret = "synthetic-canary-" + secrets.token_hex(16)
    govern("key", id=agent, account="test", provider="script", secret=secret)
    govern("model", agent=agent, model=handler.model, key=agent, rate=2)

    class Local(HTTPServer):
        def get_request(self):
            sock, address = super().get_request()
            sock.settimeout(5)
            if address[0] != self.server_address[0]:
                sock.close()
                raise ConnectionRefusedError
            return context.wrap_socket(sock, server_side=True), address

    server = stack.enter_context(Local((os.environ["TEST_LAN_IP"], 0), handler))
    server.agent, server.secret, server.reserve, server.settle = agent, secret, reserve, settle
    server.events = []
    server.address = ":".join(map(str, server.server_address))
    server.tool_rules = dict.fromkeys(handler.tools, "allow")
    rules = {"network": "allowlist", "network:" + server.address: "allow", **server.tool_rules}
    govern("template", name=agent, rules=rules)
    govern("assign", scope="agent:" + agent, template=agent)

    thread = threading.Thread(target=server.serve_forever)
    thread.start()
    stack.callback(thread.join)
    stack.callback(server.shutdown)
    return server


def deploy(stack, root, env, api, agent):
    path = "/sandboxes/" + agent
    api(path, {"cpus": 1, "memoryMiB": 384}, want=201)
    name = "zagent-" + agent
    cid = docker("inspect", "-f", "{{.Id}}", name)
    stack.callback(docker, "rm", "-fv", cid)
    docker("cp", str(root / "zagent-bridge"), cid + ":/usr/local/bin/zagent-bridge")
    api(path + "/wake", b"", want=204)
    assert docker("inspect", "-f", "{{.HostConfig.NetworkMode}}", cid) == "none"
    upload(cid, "/etc/ssl/certs/ca-certificates.crt", (root / "cert").read_text())
    target = {"targets": ["agent:" + agent], "tool": "receipt"}
    api("/tools", dict(target, action="deploy", mode="sandbox", version="1"), want=204)
    api("/tools", dict(target, action="grant"), want=204)
    start(stack, env, root / "toolhost", "-sandbox", agent, "python", "-I", "/opt/tool.py", "serve")
    docker(
        "exec",
        cid,
        "sh",
        "-ec",
        "for i in $(seq 80); do if grep -q @zagent-tool /proc/net/unix && grep -q :0C38 /proc/net/tcp; then exit 0; fi; sleep .1; done; exit 1",
    )
    return cid, target


def deny_peer(cid, peer):
    # Neither direct TCP nor CONNECT to the other Agent's gateway is permitted.
    docker(
        "exec",
        cid,
        "python",
        "-I",
        "-c",
        r"""
import socket, sys
host,port=sys.argv[1:]
with socket.socket() as direct:
    direct.settimeout(2)
    assert direct.connect_ex((host,int(port)))!=0
with socket.create_connection(("127.0.0.1",3128),timeout=5) as proxy:
    proxy.sendall(f"CONNECT {host}:{port} HTTP/1.1\r\nHost: {host}:{port}\r\n\r\n".encode())
    assert proxy.recv(100).startswith(b"HTTP/1.1 403")
""",
        *map(str, peer.server_address),
    )


def check_receipts(cid, env, api, agent, denials):
    records = list(map(json.loads, docker("exec", cid, "cat", "results").splitlines()))
    assert [row["code"] for row in records] == [200, 403]
    signing = json.loads(Path(env["ZAGENT_TOOL_DIRECTORY"]).read_text())[agent]["Keys"]["receipt"]
    verify_receipt(records[0]["data"], agent, "1", b"linked", signing)
    calls = [
        item["outcome"]
        for item in api("/tools/history")
        if item["agent"] == agent and item["action"] == "call"
    ]
    assert calls == ["not authorized"] * denials + ["ok"], calls


def connections(env, agent, address):
    action = "network/" + hashlib.sha256(address.encode()).hexdigest()
    return sql(
        env, f"SELECT code FROM sandbox_events WHERE agent='{agent}' AND action='{action}' ORDER BY at"
    )


def verify(cid, target, env, api, server, govern):
    agent = server.agent
    address = server.address
    configure(cid, "probe", "https://" + address + "/v1", True)
    first = turn(cid, {"message": "/skill-test"})
    assert first["reply"] == "recorded"
    api("/tools", dict(target, action="revoke"), want=204)
    docker("exec", cid, "touch", "revoked")
    request = {"message": "revoked-test", "session": first["session"]}
    second = turn(cid, request)
    assert second["session"] == first["session"] and second["usage"]["model_calls"] == 5
    assert second["usage"]["input_tokens"] == 55 and second["usage"]["output_tokens"] == 15
    assert second["usage"]["cost_usd"] is None
    sources = ["hook"] + ["hook", "skill", "script", "mcp", "child"] * 2
    assert docker("exec", cid, "cat", "extensions").split() == sources
    expected = [(reason, source) for source in sources for reason in ("identity", "model")]
    assert Counter(server.events) == Counter(expected + [("model", None)] * 2 + [("allow", None)] * 5)
    check_receipts(cid, env, api, agent, denials=6)
    scope = "agent:" + agent
    usage = govern("usage", scope=scope)
    assert usage["day"] == {"requests": 18, "tokens": 70, "cost": 140} and usage["concurrent"] == 0
    before = len(server.events)
    govern("model", agent=agent, model="replacement", key=agent, rate=2)
    turn(cid, request, 1, model_error=True)
    assert server.events[-1] == ("model", None)

    govern("limits", scope=scope, day={"requests": 1})
    turn(cid, request, 1, model_error=True)
    assert server.events[-1] == ("quota exhausted", None)
    govern("revoke", id=agent)
    turn(cid, request, 1, model_error=True)
    assert server.events[-1] == ("denied", None)
    govern("template", name=agent, rules={"network": "offline"})
    count = len(server.events)
    turn(cid, request, 1, model_error=True)
    assert count == len(server.events) == before + 3
    codes = connections(env, agent, address)
    assert codes == ["200"] * count + ["403"], codes
    assert docker("exec", cid, "sh", "-c", "wc -l < results") == "2"
    print(
        agent,
        "receipt 200/403, extension probes, model change, quota, revocation, CONNECT",
        Counter(codes),
        flush=True,
    )


def run(stack, image, handler, check):
    assert not docker("ps", "-aq")
    socket = os.environ["ZAGENT_SOCKET"]
    assert os.environ["DOCKER_HOST"] == "unix://" + socket
    root, env = management(
        stack,
        OIT_URL=OIT,
        ZAGENT_SOCKET=socket,
        ZAGENT_IMAGE=image,
        ZAGENT_TOOL_DIRECTORY=str(Path(stack.enter_context(tempfile.TemporaryDirectory())) / "directory"),
    )
    govern = governance(root, env)
    bind(stack, root, env, govern)

    subprocess.run(
        ["go", "build", "-o", str(root) + "/", "./cmd/toolhost", "./cmd/zagent-runtime"], check=True
    )
    subprocess.run(
        ["go", "build", "-o", root / "zagent-bridge", "./cmd/zagent-bridge"],
        env={
            **os.environ,
            "GOARCH": docker("version", "--format", "{{.Server.Arch}}"),
            "GOOS": "linux",
            "CGO_ENABLED": "0",
        },
        check=True,
    )
    (root / "zagent-bridge").chmod(0o555)
    start(stack, env, root / "zagent-runtime", "-egress")
    directory = {
        agent: {
            "TokenSHA256": hashlib.sha256(secrets.token_bytes(32)).hexdigest(),
            "Keys": {"receipt": secrets.token_hex(32)},
        }
        for agent in AGENTS
    }
    Path(env["ZAGENT_TOOL_DIRECTORY"]).write_text(json.dumps(directory))
    port = int(env["ZAGENT_PORT"])
    token = http("/sessions", {"operator": "admin", "password": env["ZAGENT_PASSWORD"]}, port=port)["token"]
    api = partial(http, port=port, token=token)
    api("/tools", {"action": "register", "version": "1", "tool": "receipt"}, want=204)
    subprocess.run(
        [
            "openssl",
            "req",
            "-x509",
            "-newkey",
            "ec",
            "-pkeyopt",
            "ec_paramgen_curve:prime256v1",
            "-nodes",
            "-days",
            "1",
            "-subj",
            "/CN=linked",
            "-addext",
            "subjectAltName=IP:" + os.environ["TEST_LAN_IP"],
            "-addext",
            "basicConstraints=critical,CA:FALSE",
            "-out",
            root / "cert",
            "-keyout",
            root / "key",
        ],
        check=True,
    )
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(root / "cert", root / "key")
    servers = [gateway(stack, root, env, agent, context, govern, handler) for agent in AGENTS]
    for server, peer in zip(servers, reversed(servers), strict=True):
        cid, target = deploy(stack, root, env, api, server.agent)
        deny_peer(cid, peer)
        check(cid, target, env, api, server, govern)


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("enable assertions")
    with ExitStack() as stack:
        run(stack, "za40:linked", Gateway, verify)
