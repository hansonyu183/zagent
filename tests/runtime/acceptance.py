"""Run only on the dedicated test engine with pre-provisioned alpha/beta/gamma disks."""
import concurrent.futures
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tempfile
import threading
import time
from urllib.error import URLError

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "tools"))
from acceptance import command, docker, http


def wait(check):
    for _ in range(100):
        if check():
            return
        time.sleep(.1)
    raise AssertionError("condition timed out")


class Probe(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"synthetic")

    def log_message(self, *_):
        pass


def run(tmp, processes, owned, address):
    password = secrets.token_hex(32)
    os.environ.update(ZAGENT_PASSWORD=password, ZAGENT_PORT="18838")
    command("go", "build", "-o", str(tmp) + "/", "./cmd/zagent", "./cmd/zagent-runtime")
    processes.append(subprocess.Popen([tmp / "zagent"]))

    def ready():
        assert processes[0].poll() is None
        try:
            http("/status", want=401)
            return True
        except URLError:
            return False

    wait(ready)
    admin = http("/sessions", {"operator": "admin", "password": password})["token"]

    def govern(action, **data):
        return http("/governance/" + action, data, admin)

    def box(agent, verb="", body=None, want=204):
        path = "/sandboxes/" + agent + ("/" + verb if verb else "")
        return http(path, body if body is not None else b"", admin, want)

    def get(agent, suffix=""):
        return http("/sandboxes/" + agent + suffix, token=admin)

    def policy(agent, idle, resident):
        from urllib.request import Request, urlopen
        req = Request("http://127.0.0.1:18838/sandboxes/" + agent + "/policy",
                      data=json.dumps(dict(idleSeconds=idle, resident=resident)).encode(),
                      headers={"Authorization": "Bearer " + admin}, method="PUT")
        with urlopen(req) as res:
            assert res.status == 204

    def inside(agent, *args):
        return docker("exec", "zagent-" + agent, *args)

    limits = dict(cpus=1, memoryMiB=256, diskMiB=128)
    box("alpha", body=dict(limits, binds=["/:/host"]), want=400)
    box("alpha", body=dict(limits, diskMiB=256), want=409)
    for agent in ("alpha", "beta"):
        govern("create", kind="user", id=agent + "-owner")
        govern("create", kind="dedicated", id=agent, owner=agent + "-owner", department="sales")
        govern("activate", agent=agent, enabled=True)
        box(agent, body=limits, want=201)
        owned.add(get(agent)["id"])
        assert get(agent, "/policy") == {"idleSeconds": 1800, "resident": False}
        box(agent, "wake")
        cfg = json.loads(docker("inspect", "zagent-" + agent))[0]
        h = cfg["HostConfig"]
        assert h["NetworkMode"] == "none" and h["ReadonlyRootfs"]
        assert [(m["Name"], m["Destination"]) for m in cfg["Mounts"]] == [("za-data-" + agent, "/workspace")]
        assert inside(agent, "cat", "/sys/fs/cgroup/cpu.max") == "100000 100000"
        assert inside(agent, "cat", "/sys/fs/cgroup/memory.max") == str(256 << 20)
        inside(agent, "sh", "-ec", 'if dd if=/dev/zero of=full bs=1M count=129 2>/tmp/error; then exit 1; fi; rm full; grep -q "No space" /tmp/error')
    print("owned mounts, CPU, memory, ENOSPC OK", flush=True)
    with concurrent.futures.ThreadPoolExecutor(2) as pool:
        probe = Path("tests/runtime/client.sh").read_text()
        jobs = [pool.submit(inside, a, "sh", "-ec", probe, "client", a, b)
                for a, b in (("alpha", "beta"), ("beta", "alpha"))]
        for job in jobs:
            job.result()
    for agent in ("alpha", "beta"):
        for kind in ("identity", "credential", "memory", "business", "session"):
            assert inside(agent, "cat", kind) == agent
    print("parallel Lynx sessions, files, credentials, tools and mount denial OK", flush=True)
    policy("beta", 1, True)
    processes.append(subprocess.Popen([tmp / "zagent-runtime", "-egress"]))

    for agent, port in (("alpha", "9998"), ("beta", "9999")):
        docker("exec", "-d", "zagent-" + agent, "nc", "-lk", "-p", port, "-e", "cat")
        wait(lambda: inside(agent, "sh", "-c", "grep -q :0C38 /proc/net/tcp && echo ready || true") == "ready")
        assert inside(agent, "sh", "-c", 'echo ok | nc -w1 127.0.0.1 "$1"', "probe", port) == "ok"

    def connect(target, allowed, agent="alpha"):
        url = ("https://" if target.endswith(":443") else "http://") + target
        result = inside(agent, "sh", "-c", 'curl -s -I --max-time 10 --proxytunnel -x http://127.0.0.1:3128 -o /dev/null -w "%{http_connect}" "$1" || :', "probe", url)
        assert result == ("200" if allowed else "403"), (agent, target, result)

    internet = "dl-cdn.alpinelinux.org:443"
    govern("template", name="net", rules={})
    govern("assign", scope="agent:alpha", template="net")
    govern("assign", scope="agent:beta", template="net")
    connect(address, False)
    for mode in ("offline", "allowlist", "intranet", "internet", "open"):
        rules = {"network": mode}
        if mode == "allowlist":
            rules["network:" + address] = "allow"
        govern("template", name="net", rules=rules)
        connect("zagent-beta:9999", False)
        connect("zagent-alpha:9998", False, "beta")
        connect("127.0.0.1:9998", False, "beta")
        inside("alpha", "sh", "-ec", "if nc -zw1 127.0.0.1 9999; then exit 1; fi")
        inside("beta", "sh", "-ec", "if nc -zw1 127.0.0.1 9998; then exit 1; fi")
        connect("127.0.0.1:9999", False)
        connect(address, mode in ("intranet", "allowlist", "open"))
        connect(internet, mode in ("internet", "open"))
        inside("alpha", "sh", "-ec", 'if nc -zw1 "$1" "$2"; then exit 1; fi', "script", *address.split(":"))
        print(mode, "peer denied, private/public and direct script checked", flush=True)
    assert inside("alpha", "curl", "-fsS", "--max-time", "5", "--proxytunnel", "-x",
                  "http://127.0.0.1:3128", "http://" + address) == "synthetic"
    govern("template", name="net", rules={"network": "allowlist", "network:" + internet: "allow"})
    connect(internet, True)
    connect(address, False)
    govern("template", name="closed", rules={"network": "offline"})
    govern("assign", scope="agent:beta", template="closed")
    with concurrent.futures.ThreadPoolExecutor(2) as pool:
        jobs = [pool.submit(connect, internet, allowed, agent)
                for agent, allowed in (("alpha", True), ("beta", False))]
        for job in jobs:
            job.result()
    govern("template", name="net", rules={"network": "open", "network:" + internet: "deny"})
    connect(internet, False)
    govern("template", name="net", rules={"network": "open"})
    govern("activate", agent="alpha", enabled=False)
    connect(internet, False)
    govern("activate", agent="alpha", enabled=True)
    policy("alpha", 2, False)
    box("alpha", "wake")
    wait(lambda: get("alpha")["status"] == "exited")
    assert get("beta")["status"] == "running"
    docker("kill", "zagent-beta")
    wait(lambda: get("beta")["status"] == "running")
    box("beta", "stop")
    policy("alpha", 1800, False)
    box("alpha", "wake")
    assert inside("alpha", "cat", "business") == "alpha"
    box("alpha", "rebuild", want=409)
    box("alpha", "stop")
    box("alpha", "rebuild")
    new = get("alpha")["id"]
    assert new not in owned
    owned.add(new)
    box("alpha", "wake")
    assert inside("alpha", "cat", "business") == "alpha"
    box("alpha", "clone/gamma", want=201)
    owned.add(get("gamma")["id"])
    box("gamma", "wake")
    inside("gamma", "sh", "-ec", "for f in cookies identity credential memory session business tools/dep-alpha; do test ! -e $f; done")
    assert get("gamma")["diskMiB"] == 128 and get("beta")["status"] == "exited"
    rows = command("psql", "-XAtc", "select code,count(*) from sandbox_events where action like 'network/%' group by code order by code")
    print("idle, resident recovery, explicit stop, rebuild, clean clone OK; audit", rows, flush=True)
    assert rows == "200|8\n403|30"
    assert command("psql", "-XAtc", "select count(*) from management_operations where code in (400,409)") == "3"


if __name__ == "__main__":
    db = "runtime_" + secrets.token_hex(6)
    assert not docker("ps", "-aq", "--filter", "label=com.zagent.agent")
    print(command("go", "version"), docker("version", "--format", "{{.Server.Version}}"),
          command("psql", "-XAtc", "show server_version"), flush=True)
    command("createdb", db)
    os.environ["PGDATABASE"] = db
    processes, owned = [], set()
    try:
        with tempfile.TemporaryDirectory() as tmp, HTTPServer((os.environ["TEST_LAN_IP"], 0), Probe) as server:
            threading.Thread(target=server.serve_forever, daemon=True).start()
            try:
                run(Path(tmp), processes, owned, "%s:%s" % server.server_address)
            finally:
                server.shutdown()
    finally:
        for proc in reversed(processes):
            proc.terminate()
            proc.wait(timeout=15)
        remaining = set(docker("ps", "-aq", "--no-trunc").splitlines()) & owned
        if remaining:
            docker("rm", "-f", *remaining)
        command("dropdb", db)
