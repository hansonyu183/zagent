"""Connect the C acceptance to the pinned management package at test build time only."""

import json
import os
import subprocess
from pathlib import Path

from tests.freehand.linked import start_ledger
from tests.recovery.s3 import command, port

IDENTITY = "5bf512ee6fbab840d7da029ebf2a4473e57a43e2"


def verify_access(stack, root, worktree, sql, *, concurrent):
    checkout = worktree.resolve()
    assert command("git", "-C", checkout, "rev-parse", "HEAD") == IDENTITY
    assert not command("git", "-C", checkout, "status", "--porcelain")
    endpoint = str(port())
    env = {"PATH": os.environ["PATH"], "PGHOST": str(root), "PGUSER": "postgres"}
    start_ledger(stack, root, env, "http://127.0.0.1:" + endpoint)
    test = Path(__file__).resolve().parent / "testdata/history_person_test.go"
    overlay = root / "overlay.json"
    overlay.write_text(
        json.dumps({"Replace": {str(checkout / "internal/management" / test.name): str(test)}})
    )
    subprocess.run(
        [
            "go",
            "test",
            "-overlay",
            overlay,
            "-race",
            "-count=1",
            "-v",
            "-run",
            "^TestHistoryConcurrent$" if concurrent else "^TestHistoryPerson$",
            "./internal/management",
        ],
        cwd=checkout,
        env={**env, "HOME": os.environ["HOME"], "ZA39_PORT": endpoint, "GOPROXY": "off"},
        check=True,
    )
    if concurrent:
        assert sql("SELECT count(*) FROM turns; SELECT n FROM readable;") == "2\n2"
        return
    assert sql(
        "SELECT id,enabled,state FROM gov_agents JOIN oit_bindings ON id=agent ORDER BY id;"
    ).splitlines() == ["alice|f|active", "bob|t|active"]
    assert sql("SELECT count(*) FROM turns; SELECT count(*) FROM readable;") == "3\n2"
