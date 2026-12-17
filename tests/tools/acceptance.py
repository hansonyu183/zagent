"""Run on a disposable Docker engine and local PostgreSQL cluster."""
import concurrent.futures
import hashlib
import hmac
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile
import time
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen


def command(*args):
    return subprocess.check_output(args, text=True).strip()


def docker(*args):
    return command("docker", "-H", "unix://" + os.environ["ZAGENT_SOCKET"], *args)


def http(path, body=None, token="", want=200, port=18838):
    if isinstance(body, dict):
        body = json.dumps(body).encode()
    req = Request(f"http://127.0.0.1:{port}" + path, data=body,
                  headers={"Authorization": "Bearer " + token, "Content-Type": "application/json"})
    try:
        res = urlopen(req, timeout=40)
    except HTTPError as err:
        res = err
    with res:
        assert res.status == want, (path, res.status, want)
        data = res.read()
        return json.loads(data) if data else None


def verify_receipt(result, agent, version, payload, key):
    digest = (hashlib.sha256 if version == "1" else hashlib.sha512)(payload.hex().encode()).hexdigest()
    message = "\0".join([agent, "receipt", version, digest]).encode()
    signature = hmac.digest(key.encode(), message, "sha256").hex()
    assert result == dict(agent=agent, version=version, digest=digest, signature=signature)


def run(tmp, processes, containers):
    prefix = "a" + secrets.token_hex(5)
    ids = [prefix + letter for letter in "abcde"]
    a, b, c, d, e = ids
    tokens = {id: secrets.token_hex(32) for id in ids}
    keys = {id: secrets.token_hex(32) for id in ids}
    directory = tmp / "directory"
    config = {id: {
        "TokenSHA256": hashlib.sha256(tokens[id].encode()).hexdigest(),
        "Keys": {"receipt": keys[id]},
    } for id in ids}
    directory.write_text(json.dumps(config))
    password = secrets.token_hex(32)
    os.environ.update(ZAGENT_PASSWORD=password, ZAGENT_TOOL_DIRECTORY=str(directory),
                      ZAGENT_PORT="18838", ZAGENT_TOOL_PORT="18839")
    command("go", "build", "-o", str(tmp) + "/", "./cmd/zagent", "./cmd/toolhost")
    for name, port, path in [("zagent", 18838, "/status"), ("toolhost", 18839, "/catalog")]:
        proc = subprocess.Popen([tmp / name])
        processes.append(proc)
        for _ in range(100):
            assert proc.poll() is None
            try:
                http(path, port=port, want=401)
                break
            except URLError:
                time.sleep(.05)
        else:
            raise AssertionError(name)
    admin = http("/sessions", {"operator": "admin", "password": password})["token"]

    def govern(action, **body):
        return http("/governance/" + action, body, admin)

    govern("create", kind="user", id=prefix)
    for agent in ids:
        govern("create", kind="dedicated", id=agent, owner=prefix,
               department="sales" if agent in (a, b) else "support")
        govern("activate", agent=agent, enabled=True)
    govern("template", name="base", rules={"tool:receipt": "allow"})
    govern("assign", scope="enterprise", template="base")
    govern("template", name="read", rules={})
    for agent in (c, d):
        govern("assign", scope="agent:" + agent, template="read")

    def apply(action, targets=(), want=204, **kwargs):
        http("/tools", dict(tool="receipt", action=action, targets=targets, **kwargs), admin, want)

    def status():
        return http("/tools/status/receipt", token=admin)["installs"]

    def call(id, version="1", want=200, seq=0):
        payload = f"synthetic-{id}-{seq}".encode()
        result = http("/call/receipt", payload, tokens[id], want, 18839)
        if want == 200:
            verify_receipt(result, id, version, payload, keys[id])

    http("/tools", {}, tokens[a], 401)
    for v in ("1", "2"):
        apply("register", version=v)
    apply("register", want=409, version="1")
    apply("deploy", ["agent:" + a], 400, mode="private")
    assert http("/catalog", token=tokens[e], port=18839) == {"receipt": ["1", "2"]}
    http("/request/receipt", b"", tokens[e], port=18839)
    call(e, want=403)
    config[e]["Keys"] = {}
    directory.write_text(json.dumps(config))
    apply("deploy", ["agent:" + e], 403, mode="private", version="1")
    for agent in (b, c):
        http("/sandboxes/" + agent, dict(cpus=1, memoryMiB=128), admin, 201)
        containers.add(docker("inspect", "-f", "{{.Id}}", "zagent-" + agent))
        http("/sandboxes/" + agent + "/start", b"", admin, 204)
    sandboxes = set(containers)
    group = ["department:sales", "template:read"]
    for target, mode in [("agent:" + a, "private"), ("agent:" + b, "sandbox"), ("template:read", "shared")]:
        apply("deploy", [target], mode=mode, version="1")
        containers.update(i["container"] for i in status().values())
    initial = status()
    assert set(initial) == set(ids[:4])
    assert initial[c]["container"] == initial[d]["container"] != initial[a]["container"]
    call(a, want=403)
    apply("grant", group)
    initial = status()
    credentials = directory.read_bytes()
    call(c)
    govern("template", name="read", rules={"tool:receipt": "deny"})
    call(c, want=403)
    recent = http("/tools/history", token=admin)[:2]
    assert [(x["agent"], x["tool"], x["action"], x["outcome"]) for x in recent] == [
        (c, "receipt", "call", result) for result in ("not authorized", "ok")]
    assert directory.read_bytes() == credentials and status() == initial
    print("signed receipt 200 -> saved denial -> next call 403, history verified")
    govern("template", name="read", rules={"operation:receipt:call": "confirm"})
    call(c, want=403)
    govern("template", name="read", rules={})
    govern("activate", agent=c, enabled=False)
    call(c, want=403)
    govern("activate", agent=c, enabled=True)
    call(d)
    for id in ids[:4]:
        call(id)
    # The client inside each isolated sandbox sends requests on stdout.
    probe = r"""
    for op in catalog request call; do
      echo '{"Action":"'"$op"'","Tool":"receipt","Input":"sample"}'
      IFS= read -r line
      echo "$line" >> /workspace/replies
    done"""
    for agent in (b, c):
        command(tmp / "toolhost", "-sandbox", agent, "sh", "-ec", probe)
        lines = docker("exec", "zagent-" + agent, "cat", "/workspace/replies").splitlines()
        catalog, request, receipt = [json.loads(line)["data"] for line in lines]
        assert catalog["receipt"] == ["1", "2"] and request["requested"] == "receipt"
        assert receipt["agent"] == agent
        assert receipt["digest"] == hashlib.sha256(b"73616d706c65").hexdigest()
    print("offline sandbox clients: catalog, request, local and shared calls OK")
    artifact = "/opt/zagent/receipt/1"
    sandbox = initial[b]["container"]
    apply("lock", ["agent:" + b])
    docker("exec", sandbox, "sh", "-ec", 'cp "$1" /tmp/original; echo "echo 1 fake" > "$1"', "sh", artifact)
    call(b, want=422)
    docker("exec", sandbox, "mv", "/tmp/original", artifact)
    apply("unlock", ["agent:" + b])
    with concurrent.futures.ThreadPoolExecutor(6) as pool:
        list(pool.map(lambda n: call((c, d)[n % 2], seq=n), range(18)))
    print("three modes, request, exclusions and 18 concurrent receipts OK")
    apply("lock", ["agent:" + a])
    apply("upgrade", group, 409, version="2")
    assert status()[a]["locked"]
    apply("unlock", ["agent:" + a])
    docker("exec", sandbox, "rm", "/usr/bin/sha512sum")
    before = set(docker("ps", "-aq").splitlines())
    apply("upgrade", group, 422, version="2")
    assert set(docker("ps", "-aq").splitlines()) == before
    docker("exec", sandbox, "test", "!", "-e", "/opt/zagent/receipt/2")
    assert status() == initial
    for id in ids[:4]:
        call(id)
    docker("exec", sandbox, "ln", "-s", "/bin/busybox", "/usr/bin/sha512sum")
    apply("upgrade", group, version="2")
    containers.update(i["container"] for i in status().values())
    for id in ids[:4]:
        call(id, "2")
    assert docker("exec", sandbox, "sh", "-c", "echo health | /opt/zagent/receipt/2").startswith("2 ")
    apply("rollback", group)
    containers.update(i["container"] for i in status().values())
    for id in ids[:4]:
        call(id)
    print("lock, dependency failure, intact batch, upgrade and rollback OK")
    apply("disable", ["agent:" + c])
    call(c, want=403)
    apply("enable", ["agent:" + c])
    call(c)
    apply("revoke", ["agent:" + c])
    call(c, want=403)
    call(d)
    apply("uninstall", ["agent:" + c])
    call(c, want=403)
    call(d)
    apply("uninstall", ["department:sales", "agent:" + d])
    assert not status()
    remaining = set(docker("ps", "-aq", "--no-trunc").splitlines())
    assert remaining & containers == sandboxes
    docker("exec", sandbox, "test", "!", "-e", "/opt/zagent/receipt/1")
    events = http("/tools/history", token=admin)
    assert {"grant", "disable", "enable", "uninstall", "request", "rollback", "revoke"} <= {x["action"] for x in events}
    assert any(x["outcome"] == "dependency or health check failed" for x in events)
    rows = command("psql", "-XAtc", "select row_to_json(t) from tool_history t order by id desc")
    records = [json.loads(line) for line in rows.splitlines()]
    for record in records:
        del record["id"], record["at"]
    assert records == [{k: v for k, v in event.items() if k != "at"} for event in events]
    assert all(secret not in rows for secret in [*keys.values(), *tokens.values(), "synthetic-"])
    print(len(events), "events; lifecycle and redacted SQL readback OK")


if __name__ == "__main__":
    database = "tools_" + secrets.token_hex(6)
    print(command("go", "version"), docker("version", "--format", "{{.Server.Version}}"),
          command("psql", "-XAtc", "show server_version"))
    command("createdb", database)
    os.environ["PGDATABASE"] = database
    processes, containers = [], set()
    try:
        with tempfile.TemporaryDirectory() as tmp:
            run(Path(tmp), processes, containers)
    finally:
        for proc in processes:
            proc.terminate()
            proc.wait()
        remaining = set(docker("ps", "-aq", "--no-trunc").splitlines()) & containers
        if remaining:
            docker("rm", "-fv", *remaining)
        command("dropdb", database)
