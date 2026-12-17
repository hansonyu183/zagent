"""Check the hot receiver's private store on the existing upgrade fixture."""
import subprocess
from contextlib import ExitStack

from tests.freehand.inbox import private_database
from tests.freehand.linked import sql


if __name__ == "__main__":
    with ExitStack() as stack:
        _, env = private_database(stack, "/tmp")
        subprocess.run(["go", "test", "-count=1", "-run", "^TestInboxUpgrade$", "./adapters/freehand"],
                       env=dict(env, ZA40_INBOX_UPGRADE="1"), check=True)
        messages = "SELECT to_jsonb(m) FROM freehand_messages m ORDER BY message_id"
        before = sql(env, messages)
        subprocess.run(["go", "test", "-race", "-count=1", "-run", "^TestInboxReady$", "./internal/freehandhost/local"],
                       env=dict(env, ZA44_PRIVATE_PROBE="1"), check=True)
        assert len(before) == 5 and before == sql(env, messages)
