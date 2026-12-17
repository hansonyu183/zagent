"""Freehand history through the real recovery service. Two disposable Docker engines only."""

import json
import os
import secrets
import tarfile
import tempfile
from contextlib import ExitStack, contextmanager
from functools import partial
from pathlib import Path

from tests.freehand import configuration, history
from tests.freehand.acceptance import docker, upload
from tests.freehand.quota import postgres
from tests.recovery.s3 import command, port, request, service, sql, wait

DB = "za_restore_history"
AGENT = "alice"
BOX = "/sandboxes/" + AGENT
RECORD = "conversations/thread.json"


@contextmanager
def management(root, socket, db, image):
    password = secrets.token_hex(32)
    api = port()
    http = partial(request, port=api)
    with service(
        root / "zagent",
        PGDATABASE=db,
        ZAGENT_PASSWORD=password,
        ZAGENT_PORT=str(api),
        ZAGENT_SOCKET=socket,
        ZAGENT_IMAGE=image,
    ) as proc:
        wait(lambda: proc.poll() is None and http("/status", want=401) is None)
        token = http("/sessions", {"operator": "admin", "password": password})["token"]
        yield partial(http, token=token)


def managed_sandbox(http, stack):
    http("/governance/create", {"kind": "user", "id": "owner"})
    http("/governance/create", {"kind": "dedicated", "id": AGENT, "owner": "owner", "department": "test"})
    http("/governance/activate", {"agent": AGENT, "enabled": True})
    http(BOX, {"cpus": 1, "memoryMiB": 384}, want=201)
    cid = http(BOX)["id"]
    stack.callback(docker, "rm", "-fv", cid)
    http(BOX + "/wake", b"", want=204)
    return cid


def source(http, stack):
    cid = managed_sandbox(http, stack)
    # Native CLI in the stock image. Keep test inputs off the system layer.
    docker("exec", cid, "mkdir", "-p", "tmp", ".freehand")
    configuration.upload_capture(cid, "/workspace/tmp")
    reader = "/workspace/tmp/history.py"
    upload(cid, reader, Path("adapters/freehand/history.py").read_text())
    upload(cid, "/workspace/.freehand/AGENTS.md", history.SNAPSHOT["enterprise"])
    settings = {
        "provider": "openai-chat",
        "model": history.SNAPSHOT["model"],
        "api_base": history.SNAPSHOT["gateway"],
        "api_key_env": "GATEWAY_PLACEHOLDER",
    }
    upload(cid, "/workspace/.freehand/config.json", json.dumps(settings))
    delta = partial(history.delta, cid, reader=reader)

    def ask(index, sid=None):
        args = ["freehand", "--json", "-p", history.MESSAGES[index]]
        if sid:
            args.extend(["--resume", sid])
        out = docker("exec", "-e", "GATEWAY_PLACEHOLDER=unused", cid, "python", "tmp/capture.py", *args)
        events = [json.loads(line) for line in out.splitlines()]
        assert events[-1]["status"] in ("done", "replied") and events[-1]["summary"] == "recorded"
        return events[0]["id"]

    sid = ask(0)
    rows, cursor = delta(sid)
    assert ask(1, sid) == sid
    extra, saved = delta(sid, cursor)
    assert [r["user"] for r in rows + extra] == history.MESSAGES[:2] and len(extra) == 1
    record = {"agent": AGENT, "session": sid, "rows": rows + extra, "cursor": saved}
    docker(
        "exec",
        cid,
        "sh",
        "-ec",
        """
        mkdir conversations
        echo pending > work
        echo "$1" > .freehand/auth.json
        echo "$1" > ".freehand/sessions/$2/private"
        printf %s "$3" > "$4"
        rm /tmp/request
    """,
        "sh",
        history.CANARY,
        sid,
        json.dumps(record),
        RECORD,
    )
    assert delta(sid) == [rows + extra, saved]
    assert (
        docker("inspect", "-f", "{{.HostConfig.Init}} {{.HostConfig.ReadonlyRootfs}}", cid) == "true false"
    )
    print("source diff", docker("diff", cid), flush=True)
    snap = http("/recovery/manual", {})[0]["snapshot_id"]
    assert (
        snap == json.loads(sql("SELECT receipts FROM recovery_log WHERE kind='manual'"))[0]["snapshot_id"]
    )
    assert ask(2, sid) == sid
    docker("exec", cid, "sh", "-ec", "echo completed > work")
    http("/recovery/restore", {"agent": AGENT, "snapshot": snap}, want=409)
    later, latest = delta(sid, saved)
    assert [r["user"] for r in later] == history.MESSAGES[2:] and latest != saved
    http(BOX + "/stop", b"", want=204)
    print("protected source", snap[:12], flush=True)
    return snap, record, cid


def verify(root, stack, target):
    remote = partial(docker, "-H", "unix://" + target)
    assert docker("info", "--format", "{{.ID}}") != remote("info", "--format", "{{.ID}}")
    assert not docker("ps", "-aq") and not remote("ps", "-aq")
    assert not remote("image", "ls", "-q") and not remote("volume", "ls", "-q")
    command("go", "build", "-o", str(root) + "/", "./cmd/zagent", "./cmd/zagent-recovery")
    key = root / "key"
    key.write_text(secrets.token_hex(32))
    key.chmod(0o600)
    repo = root / "vault"
    command("restic", "--no-cache", "-r", repo, "-p", key, "init")
    assets = root / "assets"
    assets.mkdir()
    config = root / "backup.json"
    config.write_text(
        json.dumps(
            {
                "assets": str(assets),
                "targets": [{"repo": str(repo), "passwordFile": str(key)}],
                "schedule": None,
            }
        )
    )
    os.environ["ZAGENT_BACKUP_CONFIG"] = str(config)
    image = docker("image", "inspect", "-f", "{{.Id}}", "za44:restore")
    with management(root, os.environ["ZAGENT_SOCKET"], "postgres", image) as http:
        snap, record, old = source(http, stack)

    dest = root / "restored"
    recover = [root / "zagent-recovery", "-snapshot", snap, "-db", DB]
    command(*recover, "-dir", dest)
    assert sql("SELECT snapshot FROM recovery_source", DB) == snap
    assert (
        sql(
            "SELECT owner_id,enabled,phase FROM gov_agents JOIN sandbox_holds ON agent=id WHERE id='alice'",
            DB,
        )
        == "owner|f|quarantined"
    )
    manifest = json.loads((dest / "manifest.json").read_text())["Agents"][AGENT]
    assert manifest["ID"] == old and manifest["Image"] == image
    workspace = dest / (AGENT + ".tar")
    with tarfile.open(workspace) as archive:
        names = set(archive.getnames())
        assert {".freehand/config.json", ".freehand/AGENTS.md"} <= names
        assert not any({"sessions", "tmp", "auth.json"}.intersection(Path(n).parts) for n in names)
        assert json.load(archive.extractfile(RECORD)) == record
        assert history.CANARY.encode() not in workspace.read_bytes()
    command(*recover, "-current", "postgres", "-agent", AGENT)
    assert sql("SELECT agent FROM recovery_identities WHERE checked_at IS NOT NULL", DB) == AGENT
    remote("image", "load", "-i", dest / (image + ".image"))
    stack.callback(remote, "image", "rm", image)
    with management(root, target, DB, image) as http:
        http("/recovery/restore", {"agent": AGENT, "snapshot": snap})
        new = http(BOX)["id"]
        stack.callback(remote, "rm", "-fv", new)
        http("/recovery/restore", {"agent": AGENT, "snapshot": snap}, want=409)
        assert remote("inspect", "-f", "{{.Image}}", new) == image
        box = http(BOX)
        assert new != old and box["id"] == new and box["status"] == "created"
        http(BOX + "/wake", b"", want=409)
        check = root / "check"
        remote("cp", new + ":/workspace/.", check)
        docker("cp", old + ":/workspace/work", root / "current")
        assert (root / "current").read_text().strip() == "completed"
        assert json.loads((check / RECORD).read_text()) == record
        assert (check / "work").read_text().strip() == "pending"
        for file in ("auth.json", "sessions", "config.json", "AGENTS.md"):
            assert not (check / ".freehand" / file).exists()
        print("restored history", image, old[:12], new[:12], len(record["rows"]), flush=True)


def isolate(root):
    clean = {k: os.environ[k] for k in ("PATH", "GOMODCACHE", "GOCACHE", "ZAGENT_SOCKET")}
    os.environ.clear()
    os.environ.update(
        clean,
        HOME=str(root),
        TMPDIR=str(root),
        DOCKER_HOST="unix://" + clean["ZAGENT_SOCKET"],
        PGHOST=str(root),
        PGUSER="postgres",
        PGDATABASE="postgres",
        GOPROXY="off",
        LC_ALL="C",
        GOTOOLCHAIN="local",
    )


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("requires assertions")
    with ExitStack() as stack:
        root = Path(stack.enter_context(tempfile.TemporaryDirectory(dir="/tmp"))).resolve()
        target = os.environ["ZA44_TARGET"]
        isolate(root)
        postgres(stack, root)
        verify(root, stack, target)
