"""Receive synthetic recovery material on stdin, separately from the S3 backup."""
import hashlib
import json
import os
import subprocess
import sys
from contextlib import ExitStack
from pathlib import Path

from isolated import command, docker, management, sql


def restore(root, evidence):
    image, snapshot = evidence["image"], evidence["snapshot"]
    key, cert = root / "key", root / "cert"
    key.write_text(evidence["password"])
    cert.write_text(evidence["cert"])
    dest, db = root / "data/recovered", "za_restore_workspace"
    config = root / "backup.json"
    config.write_text(json.dumps({
        "targets": [{"repo": evidence["remote"], "passwordFile": str(key)}],
        "assets": str(dest / "assets"), "schedule": None,
    }))
    os.environ.update(evidence["aws"], RESTIC_CACERT=str(cert), ZAGENT_BACKUP_CONFIG=str(config))
    recover = ["zagent-recovery", "-snapshot", snapshot, "-db", db]
    command(*recover, "-dir", dest)
    assert sql("SELECT snapshot FROM recovery_source", db) == snapshot
    state = """SELECT enabled,phase,active,resident,checked_at IS NULL
        FROM gov_agents a JOIN sandbox_holds h ON a.id=h.agent
        JOIN sandbox_schedule USING(agent) JOIN recovery_identities USING(agent)
        WHERE a.id='alice' AND owner_id IS NULL AND ledger IS NULL AND operator IS NULL"""
    assert sql(state, db) == "f|quarantined|f|f|t"
    assert sql("SELECT count(*) FROM oit_bindings", db) == "0"
    assert sql("SELECT count(*) FROM gov_assignments", db) == "0"
    assert json.loads((dest / "assets/settings.json").read_text()) == {"image": image}
    assert hashlib.sha256((dest / "assets/receipt").read_bytes()).hexdigest() == evidence["tool"]
    assert sql("SELECT releases->>'1',installs FROM tool_library WHERE name='receipt'", db) == evidence["tool"] + "|{}"
    docker("load", "-i", dest / (image + ".image"))
    assert docker("run", "--rm", "--pull", "never", "--network", "none", "--read-only",
                  image, "freehand", "--version") == "freehand 0.1.5"
    print("Fresh server: platform quarantined, old grants absent, package, settings and image verified", flush=True)

    # Initialize a separate authority database and load only the frozen current identities.
    command("createdb", "current")
    tools = Path("bin").resolve()
    with management(tools, PGDATABASE="current", ZAGENT_BACKUP_CONFIG=""):
        pass
    subprocess.run(["psql", "-Xq", "-d", "current", "-v", "ON_ERROR_STOP=1"],
                   input=evidence["authority"], text=True, check=True)
    command(*recover, "-current", "current", "-agent", "alice")
    (dest / "alice.tar").unlink()  # The workspace must come from S3 again.
    box = "/sandboxes/alice"
    with ExitStack() as stack:
        api = stack.enter_context(management(tools, image=image, PGDATABASE=db))
        api("/governance/check", {"agent": "alice", "resource": "operation:receipt:call"}, want=403)
        api("/recovery/restore", {"agent": "alice", "snapshot": snapshot})
        restored = api(box)["id"]
        stack.callback(docker, "rm", "-fv", restored)
        assert restored != evidence["source"]
        api(box + "/wake", b"", want=409)
        assert docker("inspect", "-f", "{{.Image}} {{.State.Status}}", restored) == image + " created"
        assert sql(state, db) == "f|restored|f|f|f"
        report = root / "report"
        docker("cp", restored + ":/workspace/work/report", report)
        actual = hashlib.sha256(report.read_bytes()).hexdigest()
        assert actual == evidence["expected"]
        print("S3 workspace", snapshot[:12], "SHA-256", actual, "new container stopped, wake denied")


if __name__ == "__main__":
    if not __debug__:
        sys.exit("assertions required")
    restore(Path(os.environ["TMPDIR"]), json.load(sys.stdin))
