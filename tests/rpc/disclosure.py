"""Independent host processes with disposable PostgreSQL and #122 in a temporary tree."""
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.inbox import private_database
from tests.freehand.linked import sql

with ExitStack() as stack:
    root, env = private_database(stack, None)
    for database in ("source", "mail"):
        subprocess.run(["createdb", database], env=env, check=True)
    src = root / "src"
    src.mkdir()
    for args in (["HEAD"], ["bbba4b1eefbcab95455a399f0cc935cb10d3dd83", "internal/collaboration"]):
        subprocess.run(["tar", "xf", "-", "-C", src], input=subprocess.check_output(["git", "archive", *args]), check=True)
    (src / "internal/scheduler/task.go").write_bytes(Path("tests/recovery/testdata/task.go").read_bytes())
    (src / "internal/freehandhost/disclosure/mailbox_test.go").write_bytes(Path("tests/rpc/testdata/disclosure.go").read_bytes())
    binary = root / "run"
    subprocess.run(["go", "test", "-tags", "collaboration", "-race", "-c", "-o", binary,
                    "./internal/freehandhost/disclosure"], cwd=src, check=True)
    calls = root / "calls"

    def phase(name, request="", count=1):
        options = dict(env, ZA49_PHASE=name, ZA49_ID=request, ZA49_CALLS=str(calls), GORACE="atexit_sleep_ms=0")
        jobs = [subprocess.Popen([binary, "-test.run=^TestDisclosure$"], env=options) for _ in range(count)]
        codes = [job.wait() for job in jobs]
        assert codes == [0] * count, (name, codes)

    phase("stage")
    phase("discover")
    ids = dict(row.split("|") for row in sql(env, """
        SELECT occurrence,r.id FROM collaboration_requests r JOIN collaboration_tasks t ON r.task_id=t.id
    """))
    phase("deliver", ids["ok"], 2)
    phase("receipt", ids["ok"])
    phase("lost", ids["ok"])
    phase("crash", ids["crash"])
    phase("retry", ids["crash"])
    phase("changed", ids["revoked"])
    phase("revoke", ids["revoked"])
    assert calls.read_text().splitlines() == [ids["ok"], ids["crash"]]
    assert sql(dict(env, PGDATABASE="mail"), """
        SELECT message_id,reply IS NOT NULL FROM freehand_messages ORDER BY reply NULLS LAST
    """) == [ids["ok"] + "|t", ids["crash"] + "|f"]
