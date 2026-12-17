"""Personal preferences in a disposable Inbox and networkless Freehand."""

import subprocess
from contextlib import ExitStack

from tests.freehand.inbox import fixture
from tests.freehand.linked import sql

with ExitStack() as stack:
    _, env, box = fixture(stack, "deepseek-chat")
    subprocess.run(
        ["go", "test", "-count=1", "-run", "^TestPersonalMemory$", "./adapters/freehand"],
        env=dict(env, ZA44_MEMORY_BOX=box),
        check=True,
    )
    assert sql(env, """
        SELECT memory_version, preferences FROM freehand_messages
        WHERE preferences IS NOT NULL ORDER BY memory_version
    """) == ['1|{"格式": "表格"}', '2|{"格式": "列表"}', '3|{}']
    assert sql(env, """
        SELECT count(DISTINCT native_session), count(*) FROM freehand_messages
    """) == ["3|9"]
