"""Independent host processes with disposable PostgreSQL and #122 in a temporary tree."""
import argparse
import json
import os
import secrets
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.inbox import private_database
from tests.freehand.linked import sql
from tests.tools.acceptance import docker

parser = argparse.ArgumentParser()
parser.add_argument("--installed", choices=("codex", "pi"))
framework = parser.parse_args().installed

with ExitStack() as stack:
    root, env = private_database(stack, None)
    for database in ("source", "mail"):
        subprocess.run(["createdb", database], env=env, check=True)
    src = root / "src"
    src.mkdir()
    candidate = ["bbba4b1eefbcab95455a399f0cc935cb10d3dd83", "internal/collaboration",
                 "tests/management/signer.bash", "tests/management/testdata/collab_overlay.py",
                 "tests/management/testdata/collab_sign.go"]
    for args in (["HEAD"], candidate):
        subprocess.run(["tar", "xf", "-", "-C", src], input=subprocess.check_output(["git", "archive", *args]), check=True)
    (src / "internal/scheduler/task.go").write_bytes(Path("tests/recovery/testdata/task.go").read_bytes())
    (src / "internal/freehandhost/disclosure/mailbox_test.go").write_bytes(Path("tests/rpc/testdata/disclosure.go").read_bytes())
    signer = (src / "internal/collaboration/signer_test.go").read_text()
    (src / "internal/freehandhost/disclosure/signer_test.go").write_text(
        signer.replace("package collaboration_test", "package disclosure"))
    binary = root / "run"
    subprocess.run(["go", "test", "-tags", "collaboration", "-race", "-c", "-o", binary,
                    "./internal/freehandhost/disclosure"], cwd=src, check=True)
    calls = root / "calls"

    def phase(name, request="", count=1):
        options = dict(env, ZA49_PHASE=name, ZA49_ID=request, ZA49_CALLS=str(calls), GORACE="atexit_sleep_ms=0")
        jobs = [subprocess.Popen([binary, "-test.run=^TestDisclosure$"], env=options, cwd=src) for _ in range(count)]
        codes = [job.wait() for job in jobs]
        assert codes == [0] * count, (name, codes)

    env["ZA49_INSTALLED"] = framework or ""
    if framework:
        assert os.environ["DOCKER_HOST"] == "unix://" + env["ZAGENT_SOCKET"] and not docker("ps", "-aq")
        # Same no-listener employee signer and ledger as #140.
        env["ZA39_BIN"] = str(root)
        env["OIT_SRC"] = str(Path(os.getenv("OIT_SRC", "../oit-go")).resolve())
        fixture = src / "tests/management/testdata/collab_sign.go"
        fixture.write_text(fixture.read_text().replace('"trial"', '"west"'))
        subprocess.run(["bash", "-ec", 'src=$OIT_SRC pin=225a0a465a8a6fc81c84e1dda63d3ac1e238560a; '
                        'source tests/management/signer.bash'], cwd=src, env=env, check=True)
        subprocess.run(["createdb", "ledger"], env=env, check=True)
        subprocess.run(["psql", "-Xq", "-v", "ON_ERROR_STOP=1", "-d", "ledger", "-f",
                        "tests/management/ledger.sql"], cwd=src, env=env, check=True)
        (root / "config").write_text(json.dumps({"listen": "127.0.0.1:0", "ledgers": [
            dict(id="west", driver="postgres", schema="isolated", dsn="dbname=ledger sslmode=disable")
        ]}))
        env.update(ZAGENT_VAULT_KEY=secrets.token_hex(32), ZAGENT_RPC_GATEWAY="https://gateway.test/v1")
        env["ZAGENT_" + framework.upper() + "_IMAGE"] = docker("image", "inspect", "-f", "{{.Id}}", "za49:host-" + framework)
    phase("stage")
    ids = dict(row.split("|") for row in sql(env, """
        SELECT occurrence,r.id FROM collaboration_requests r JOIN collaboration_tasks t ON r.task_id=t.id
    """))
    if framework:
        first = root / "first"
        subprocess.run(["go", "build", "-o", first, "./cmd/zagent-first-install"], cwd=src, check=True)
        receipt = json.loads(subprocess.check_output(
            [first, "-agent", "requester", "-version", "1", "-disk", "256"], env=env, cwd=src))
        cid = receipt["containerId"]
        stack.callback(docker, "rm", "-fv", cid)
        assert receipt["loaded"] and receipt["framework"] == framework
        assert docker("inspect", "-f", "{{.HostConfig.NetworkMode}}", cid) == "none"
        docker("exec", cid, "touch", "/workspace/check-disclosure")
        docker("stop", "-t", "1", cid)
        phase("installed", ids["ok"])
        assert docker("exec", cid, "cat", "/workspace/disclosure.calls") == "color"
        docker("stop", "-t", "1", cid)
        state = ("inspect", "-f", "{{.State.Status}} {{.State.StartedAt}}", cid)
        stopped = docker(*state)
        phase("receipt", ids["ok"])
        phase("replay", ids["ok"])
        assert stopped.startswith("exited ") and docker(*state) == stopped
        assert sql(env, """
            SELECT r.state,r.decided_by,r.requester,t.owner,b.occurrence FROM collaboration_requests r
            JOIN collaboration_tasks t ON r.task_id=t.id JOIN scheduler_batches b ON b.id=t.batch_id
        """) == ["approved|buyer|requester|buyer|ok"]
        assert sql(dict(env, PGDATABASE="mail"), """
            SELECT message_id,agent,turn,native_session<>'',reply FROM freehand_messages
        """) == [ids["ok"] + "|requester|1|t|received"]
        print(framework, receipt["frameworkVersion"], "one scoped input and a durable native receipt")
        raise SystemExit(0)

    phase("discover")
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
