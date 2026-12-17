"""Exclusive empty engine with a fresh za-data-alice quota volume and synthetic OIT."""

import os
import subprocess
from contextlib import ExitStack

from tests.freehand.linked import sql
from tests.runtime.first_install import prepare, run as install
from tests.tools.acceptance import docker


def unbound(stack):
    host, env, govern, cmd = prepare(stack, "alice")
    # The resolver fixture ends by unbinding this enabled user through oit.Stop.
    subprocess.run(
        ["go", "test", "-count=1", "-run", "^TestResolveSelf$", "./internal/freehandhost"],
        env={**env, "HOME": os.environ["HOME"], "ZA40_SELF": "enabled"},
        check=True,
    )
    assert sql(env, """SELECT state FROM oit_bindings JOIN gov_agents ON agent=id
        WHERE agent='alice' AND enabled AND is_primary""") == ["unbound"]
    result = subprocess.run(cmd, env=host, capture_output=True)
    assert result.returncode != 0 and not result.stdout and not docker("ps", "-aq")
    assert not sql(env, "SELECT 1 FROM sandbox_schedule UNION ALL SELECT 1 FROM sandbox_installations")
    assert not govern("configuration", agent="alice").get("appliedVersion")
    print("unbound user refused without registration")


if __name__ == "__main__":
    with ExitStack() as stack:
        unbound(stack)
    with ExitStack() as stack:
        install(stack, "alice")
