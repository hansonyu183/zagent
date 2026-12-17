"""Local HTTPS S3 acceptance. Requires a disposable, empty Docker engine."""
from contextlib import contextmanager
from functools import partial
import hashlib
import json
import os
from pathlib import Path
import secrets
import shlex
import socket
import subprocess
import sys
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from recovery.acceptance import command, docker, request, sql, wait


def port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


@contextmanager
def service(*args, **env):
    proc = subprocess.Popen(args, env={**os.environ, **env})
    try:
        yield proc
    finally:
        proc.terminate()
        proc.wait(timeout=20)


def run(root):
    assert not docker("ps", "-aq")
    command("go", "build", "-o", str(root) + "/", "./cmd/zagent", "./cmd/zagent-recovery")
    cert = root / "cert.pem"
    tls_key = root / "key.pem"
    command("openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256",
            "-nodes", "-days", "1", "-subj", "/CN=localhost", "-addext",
            "subjectAltName=IP:127.0.0.1", "-keyout", tls_key, "-out", cert)
    endpoint = port()
    storage = root / "objects"
    (storage / "backup").mkdir(parents=True)
    access, secret = secrets.token_hex(10), secrets.token_hex(32)
    with service("versitygw", "--quiet", "--port", f"127.0.0.1:{endpoint}",
                 "--cert", cert, "--key", tls_key, "posix", storage,
                 ROOT_ACCESS_KEY_ID=access, ROOT_SECRET_ACCESS_KEY=secret) as gateway:
        def ready():
            assert gateway.poll() is None
            with socket.socket() as sock:
                return sock.connect_ex(("127.0.0.1", endpoint)) == 0

        wait(ready)
        os.environ.update(RESTIC_CACERT=str(cert), AWS_ACCESS_KEY_ID=access,
                          AWS_SECRET_ACCESS_KEY=secret, AWS_DEFAULT_REGION="us-east-1",
                          AWS_EC2_METADATA_DISABLED="true")
        verify(root, f"s3:https://127.0.0.1:{endpoint}/backup")


def verify(root, remote):
    assets = root / "assets"
    assets.mkdir()
    payload = assets / "sample"
    payload.write_bytes(secrets.token_bytes(65536))
    expected = hashlib.sha256(payload.read_bytes()).digest()
    local = root / "local"
    targets = []
    for repo, key in [(str(local), root / "local.key"), (remote, root / "object.key")]:
        key.write_text(secrets.token_hex(32))
        key.chmod(0o600)
        command("restic", "--no-cache", "-r", repo, "-p", key, "init")
        targets.append(dict(repo=repo, passwordFile=str(key)))
    config = root / "backup.json"
    config.write_text(json.dumps(dict(assets=str(assets), targets=targets, schedule=None)))
    os.environ["ZAGENT_BACKUP_CONFIG"] = str(config)

    @contextmanager
    def management(**env):
        password, api = secrets.token_hex(32), port()
        http = partial(request, port=api)
        with service(root / "zagent", ZAGENT_PORT=str(api), ZAGENT_PASSWORD=password,
                     ZAGENT_IMAGE="unused-empty-engine", **env) as host:
            wait(lambda: host.poll() is None and http("/status", want=401) is None)
            token = http("/sessions", dict(operator="admin", password=password))["token"]
            yield partial(http, token=token)

    with management() as http:
        http("/governance/create", dict(kind="user", id="sample"))
        receipts = http("/recovery/manual", {})
        assert len(receipts) == 2

    payload.write_bytes(b"changed")
    with management(AWS_SECRET_ACCESS_KEY=secrets.token_hex(32)) as denied:
        denied("/recovery/manual", {}, want=503)
    assert json.loads(sql("SELECT receipts FROM recovery_log WHERE kind='manual'")) == receipts
    codes = sql("SELECT code FROM management_operations WHERE action='POST /recovery/manual' ORDER BY at")
    assert codes == "200\n503"
    for i, target in enumerate(targets):
        repo = ["restic", "--no-cache", "-r", target["repo"], "-p"]
        snapshots = json.loads(command(*repo, target["passwordFile"], "snapshots", "--json"))
        assert len(snapshots) == (2 if i == 0 else 1)
        assert receipts[i]["snapshot_id"] in {s["id"] for s in snapshots}
        wrong = subprocess.run([*repo, targets[1-i]["passwordFile"], "snapshots"], capture_output=True)
        assert wrong.returncode == 12, wrong.returncode
    print("Both snapshots verified, exchanged repository passwords rejected", flush=True)
    print("Invalid S3 secret, local partial snapshot only, HTTP/audit 503, one success", flush=True)

    local.rename(root / "offline")
    (root / "local.key").unlink()
    payload.unlink()
    command("dropdb", os.environ["PGDATABASE"])
    dest = root / "recovered"
    db = "za_restore_s3"
    snapshot = receipts[1]["snapshot_id"]
    command(root / "zagent-recovery", "-target", "1", "-snapshot", snapshot, "-db", db, "-dir", dest)
    assert hashlib.sha256((dest / "assets/sample").read_bytes()).digest() == expected
    assert sql("SELECT snapshot FROM recovery_source", db) == snapshot
    assert sql("SELECT id,enabled,phase FROM gov_agents JOIN sandbox_holds ON agent=id", db) == "sample|f|quarantined"
    print("Object-only restore", snapshot[:12], "SHA-256 matched, restored database quarantined")


if __name__ == "__main__":
    if not __debug__:
        sys.exit("assertions required")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        clean = {k: os.environ[k] for k in ("PATH", "ZAGENT_SOCKET", "GOMODCACHE", "GOCACHE")}
        os.environ.clear()
        os.environ.update(clean, HOME=tmp, TMPDIR=tmp, GOPROXY="off", GOTOOLCHAIN="local",
                          LC_ALL="C", PGHOST=tmp, PGDATABASE="source", PGPORT="55528")
        pg = root / "pg"
        command("initdb", "-D", pg, "-A", "trust", "--no-locale", "-E", "UTF8")
        command("pg_ctl", "-D", pg, "-l", root / "pg.log", "-o", f"-h '' -k {shlex.quote(tmp)}", "start")
        try:
            command("createdb", "source")
            run(root)
        finally:
            command("pg_ctl", "-D", pg, "stop", "-m", "fast")
