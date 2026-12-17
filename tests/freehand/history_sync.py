"""Private PostgreSQL and synthetic journal read by Freehand 0.1.5."""
import subprocess
from contextlib import ExitStack
from importlib.metadata import version

from tests.freehand.inbox import private_database
from tests.freehand.linked import sql

with ExitStack() as stack:
    assert version("freehand-ai") == "0.1.5"
    _, env = private_database(stack, None)
    subprocess.run(["createdb", "inbox"], env=env, check=True)
    subprocess.run(
        ["go", "test", "-race", "-count=1", "-run", "^TestHistorySync$", "./adapters/freehand"],
        env=dict(env, ZA44_SYNC="1"),
        check=True,
    )
    assert sql(env, "SELECT count(*) FROM scheduler_batches WHERE state='done'") == ["3"]
    assert sql(dict(env, PGDATABASE="inbox"), """
        SELECT message_id,turn,question,input_tokens,output_tokens,length(digest)
        FROM freehand_history ORDER BY turn
    """) == ["one|1|alpha|5|2|64", "two|2|beta|9|3|64"]
