"""Private PostgreSQL, backup repositories and authenticated management for recovery tests."""
from contextlib import contextmanager
from functools import partial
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


def repositories(root, locations):
    targets = []
    for repo, key in locations:
        key.write_text(secrets.token_hex(32))
        key.chmod(0o600)
        command("restic", "--no-cache", "-r", repo, "-p", key, "init")
        targets.append(dict(repo=repo, passwordFile=str(key)))
    config = root / "backup.json"
    config.write_text(json.dumps(dict(assets=str(root / "assets"), targets=targets, schedule=None)))
    os.environ["ZAGENT_BACKUP_CONFIG"] = str(config)
    return targets


@contextmanager
def management(root, *, image="unused-empty-engine", **env):
    password, api = secrets.token_hex(32), port()
    http = partial(request, port=api)
    with service(root / "zagent", ZAGENT_PORT=str(api), ZAGENT_PASSWORD=password,
                 ZAGENT_IMAGE=image, **env) as host:
        wait(lambda: host.poll() is None and http("/status", want=401) is None)
        token = http("/sessions", dict(operator="admin", password=password))["token"]
        yield partial(http, token=token)


def isolated(run):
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
            assert not docker("ps", "-aq")
            command("go", "build", "-o", str(root) + "/", "./cmd/zagent", "./cmd/zagent-recovery")
            run(root)
        finally:
            command("pg_ctl", "-D", pg, "stop", "-m", "fast")
