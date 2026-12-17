"""Local HTTPS S3 acceptance. Requires a disposable, empty Docker engine."""
import hashlib
import json
import os
import secrets
import socket
import subprocess

from isolated import command, isolated, management, port, repositories, service, sql, wait


def run(root, check):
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
        check(root, f"s3:https://127.0.0.1:{endpoint}/backup")


def verify(root, remote):
    assets = root / "assets"
    assets.mkdir()
    payload = assets / "sample"
    payload.write_bytes(secrets.token_bytes(65536))
    expected = hashlib.sha256(payload.read_bytes()).digest()
    local = root / "local"
    targets = repositories(root, [(str(local), root / "local.key"), (remote, root / "object.key")])
    with management(root) as http:
        http("/governance/create", dict(kind="user", id="sample"))
        receipts = http("/recovery/manual", {})
        assert len(receipts) == 2

    payload.write_bytes(b"changed")
    with management(root, AWS_SECRET_ACCESS_KEY=secrets.token_hex(32)) as denied:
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
    isolated(lambda root: run(root, verify))
