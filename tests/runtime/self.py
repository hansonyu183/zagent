"""Resolve an authenticated personal target against a disposable OIT ledger."""

import os
import subprocess
from contextlib import ExitStack

from tests.freehand.linked import OIT, bind, sql
from tests.freehand.quota import governance, management


def verify(stack):
    root, env = management(stack, OIT_URL=OIT)
    govern = governance(root, env)
    bind(stack, root, env, govern)
    for phase in ("disabled", "enabled"):
        govern("activate", agent="alice", enabled=phase == "enabled")
        subprocess.run(
            ["go", "test", "-race", "-count=1", "-run", "^TestResolveSelf$", "./internal/freehandhost"],
            env={**env, "HOME": os.environ["HOME"], "ZA40_SELF": phase},
            check=True,
        )
    assert sql(env, "SELECT state FROM oit_bindings WHERE agent='alice'") == ["unbound"]


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
