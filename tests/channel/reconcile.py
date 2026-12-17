"""Reconcile an ambiguous Freehand completion through the employee Dispatch."""
import os
import subprocess
import tempfile
from contextlib import ExitStack
from pathlib import Path
from shutil import copyfile

from tests.freehand.linked import archive_oit, sql
from tests.freehand.quota import postgres


def workspace(stack, revision="4b1957c05b6702ed1282a3a7c3b6955b8cae5bae"):
    root = Path(stack.enter_context(tempfile.TemporaryDirectory(dir="/tmp"))).resolve()
    upstream = root / "oit-go"
    archive_oit(upstream, revision)
    subprocess.run(["bash", "tests/firstsend/workspace.sh", root, Path.cwd()], cwd=upstream, check=True)
    adapter = root / "zagent/adapters/channel"
    copyfile("adapters/channel/freehand.go", adapter / "freehand.go")
    return root, upstream


def verify(stack):
    root, upstream = workspace(stack)
    copyfile("tests/channel/testdata/probe.go", root / "zagent/adapters/channel/probe.go")
    copyfile("tests/channel/testdata/reconcile_test.go", upstream / "cmd/oit/httpapi/reconcile_test.go")

    postgres(stack, root)
    env = dict(PATH=os.environ["PATH"], HOME=os.environ["HOME"], PGHOST=str(root), PGUSER="postgres",
               PGDATABASE="postgres", GOWORK=str(root / "go.work"), GOPROXY="off")
    for db in ("inbox", "channel"):
        subprocess.run(["createdb", db], env=env, check=True)
    mapping = dict(env, PGDATABASE="channel")
    sql(mapping, (upstream / "internal/firstsend/schema.sql").read_text())
    sql(env, """CREATE VIEW oit_bindings AS SELECT 'trial' ledger,'worker' operator,'active' state,'alice' agent;
        CREATE VIEW oit_agents AS SELECT 'alice' agent,'user' kind;
        CREATE VIEW gov_agents AS SELECT 'alice' id,NULL owner_id,true enabled""")
    subprocess.run(["go", "test", "-race", "-count=1", "-run", "^TestReconcileOriginal$", "./cmd/oit/httpapi"],
                   cwd=upstream, env=env, check=True)
    ids = sql(mapping, """SELECT message_id,conversation_id FROM oit_channel.first_send
        WHERE attempted ORDER BY client_request_id""")
    first, pending = ids
    assert sql(dict(env, PGDATABASE="inbox"), """SELECT message_id,conversation,turn,reply
        FROM freehand_messages ORDER BY turn NULLS LAST""") == [first + "|1|done", pending + "||"]


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
