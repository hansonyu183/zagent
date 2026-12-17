"""Run on a disposable empty engine with the unmodified adapters/freehand image."""
from contextlib import ExitStack
from functools import partial
import json
import os
from pathlib import Path
import secrets
import tarfile
import tempfile

from tests.freehand.quota import management
from tests.recovery.acceptance import command, docker, request


def run(root, stack):
    assert not docker("ps", "-aq")
    image = docker("image", "inspect", "-f", "{{.Id}}", os.environ["ZAGENT_IMAGE"])
    assets, repo, key = root / "assets", root / "repo", root / "key"
    assets.mkdir()
    key.write_text(secrets.token_hex(32))
    key.chmod(0o600)
    restic = partial(command, "restic", "--no-cache", "-r", repo, "-p", key)
    restic("init")
    config = root / "backup.json"
    config.write_text(json.dumps(dict(assets=str(assets), schedule=None,
                                      targets=[dict(repo=str(repo), passwordFile=str(key))])))
    _, env = management(stack, ZAGENT_BACKUP_CONFIG=str(config), ZAGENT_IMAGE=image,
                        ZAGENT_SOCKET=os.environ["ZAGENT_SOCKET"], TMPDIR=str(root), HOME=str(root))
    http = partial(request, port=int(env["ZAGENT_PORT"]))
    token = http("/sessions", dict(operator="admin", password=env["ZAGENT_PASSWORD"]))["token"]
    api = partial(http, token=token)
    box = "/sandboxes/probe"
    api(box, dict(cpus=1, memoryMiB=128), want=201)
    cid = api(box)["id"]
    stack.callback(docker, "rm", "-fv", cid)
    api(box + "/wake", b"", want=204)
    assert docker("inspect", "-f", "{{.Image}} {{.HostConfig.Init}} {{.HostConfig.ReadonlyRootfs}}", cid) == image + " true false"
    docker("exec", cid, "sh", "-ec", "echo synthetic > proof")
    print(docker("diff", cid), flush=True)
    snapshot = api("/recovery/manual", {})[0]["snapshot_id"]
    dest = root / "readback"
    restic("restore", snapshot, "--target", dest, "--verify")
    with tarfile.open(dest / "probe.tar") as archive:
        assert archive.extractfile("proof").read() == b"synthetic\n"
    docker("exec", cid, "sh", "-ec", "echo extra > /opt/zagent/untracked")
    api("/recovery/manual", {}, want=409)
    assert docker("exec", cid, "cat", "/opt/zagent/untracked") == "extra"
    assert [s["id"] for s in json.loads(restic("snapshots", "--json"))] == [snapshot]
    print("Manual backup verified", snapshot[:12], "extra system file rejected, sandbox retained")


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("assertions required")
    with tempfile.TemporaryDirectory() as tmp, ExitStack() as stack:
        run(Path(tmp), stack)
