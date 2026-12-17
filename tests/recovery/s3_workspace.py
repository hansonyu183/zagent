"""One S3 repository, an empty throwaway engine and a synthetic personal binding."""
import hashlib
import json
import os
import subprocess
import sys
from contextlib import ExitStack
from pathlib import Path
from urllib.parse import urlsplit

from isolated import command, docker, isolated, management, repositories, sql
from s3 import run

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
from tests.freehand.linked import OIT, bind


def verify(root, remote):
    assets = root / "assets"
    assets.mkdir()
    package = Path("internal/toolkit/packages/receipt/1").read_bytes()
    (assets / "receipt").write_bytes(package)
    (assets / "settings.json").write_text(json.dumps({"image": image}))
    directory = root / "directory"
    directory.write_text("{}")
    key = root / "object.key"
    repositories(root, [(remote, key)])
    box = "/sandboxes/alice"
    with ExitStack() as stack:
        api = stack.enter_context(management(root, image=image, OIT_URL=OIT, ZAGENT_TOOL_DIRECTORY=str(directory)))
        # The synthetic ledger and binding test need neither Docker nor S3 credentials.
        env = {k: v for k, v in os.environ.items() if k.startswith(("PG", "GO")) or k in ("PATH", "HOME", "TMPDIR")}
        bind(stack, root, env, lambda action, **params: api("/governance/" + action, params))
        api("/tools", {"tool": "receipt", "action": "register", "version": "1"}, want=204)
        api("/governance/template", {"name": "prior", "rules": {"tool:receipt": "allow"}})
        api("/governance/assign", {"scope": "agent:alice", "template": "prior"})
        api("/governance/check", {"agent": "alice", "resource": "operation:receipt:call"})
        api(box, {"cpus": 1, "memoryMiB": 128}, want=201)
        source = api(box)["id"]
        stack.callback(docker, "rm", "-fv", source)
        api(box + "/wake", b"", want=204)
        assert docker("inspect", "-f", "{{.Image}} {{.HostConfig.Init}} {{.HostConfig.ReadonlyRootfs}}", source) == image + " true false"
        docker("exec", source, "sh", "-ec", "mkdir work && head -c 65536 /dev/urandom >work/report")
        expected = docker("exec", source, "sha256sum", "work/report").split()[0]
        snapshot = api("/recovery/manual", {})[0]["snapshot_id"]

    assert not docker("ps", "-aq") and not docker("volume", "ls", "-q")
    entries = json.loads(command("restic", "--no-cache", "-r", remote, "-p", key, "snapshots", "--json"))
    assert [item["id"] for item in entries] == [snapshot]
    # Send only current identity rows from the frozen authority, never the historical dump.
    assert sql("SELECT count(*) FROM oit_bindings WHERE sealed IS NOT NULL") == "0"
    authority = command("pg_dump", "--data-only", "--table=gov_agents", "--table=oit_agents",
                        "--table=oit_bindings", os.environ["PGDATABASE"])
    evidence = {
        "remote": remote, "snapshot": snapshot, "image": image, "source": source,
        "expected": expected, "tool": hashlib.sha256(package).hexdigest(), "authority": authority,
        "cert": Path(os.environ["RESTIC_CACERT"]).read_text(), "password": key.read_text(),
        "aws": {k: v for k, v in os.environ.items() if k.startswith("AWS_")},
    }
    port = urlsplit(remote[3:]).port
    subprocess.run([
        "ssh", "-F", ssh_config, "-S", "none", "-o", "ControlMaster=no", "-o", "Hostname=127.0.0.1",
        "-o", "ExitOnForwardFailure=yes", "-R", f"127.0.0.1:{port}:127.0.0.1:{port}",
        "lima-colima-za52dr", "cd /tmp/za52-target && sh tests/recovery/new_server.sh",
    ], input=json.dumps(evidence), text=True, check=True)


if __name__ == "__main__":
    ssh_config = os.environ["ZA52_SSH_CONFIG"]
    image = os.environ["ZAGENT_IMAGE"]
    src = os.getenv("OIT_SRC", "../oit-go")

    def replay(root):
        os.environ["OIT_SRC"] = src
        run(root, verify)

    isolated(replay)
