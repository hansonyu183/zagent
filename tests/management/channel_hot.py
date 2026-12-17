"""Private, offline hot delivery. Same disposable host requirements as channel.py."""

import os
import socket
import subprocess
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.linked import sql
from tests.management.channel import build, install
from tests.management.channel_payables import REV
from tests.runtime.first_install import prepare
from tests.tools.acceptance import docker


class Fixture(ExitStack):
    # Keep the exact child started by prepare, leaving OIT and PostgreSQL alive.
    def enter_context(self, cm):
        if isinstance(cm, subprocess.Popen) and Path(cm.args[0]).name == "zagent":
            self.manager = cm
        return super().enter_context(cm)


def verify(stack):
    root, src = build(stack, "hot", REV)
    os.environ["OIT_SRC"] = str(src)
    subprocess.run(["go", "test", "-race", "-c", "-o", root / "agent",
                    "tests/management/testdata/hot_test.go"], check=True)
    host, env, govern, cmd = prepare(stack, "alice")
    channel = install(stack, src, host, govern, cmd, cold=False)
    inspect = ("inspect", "-f", "{{.HostConfig.NetworkMode}} {{.State.Running}} {{.Id}} {{.State.StartedAt}}", "zagent-alice")
    started = docker(*inspect)
    assert started.startswith("none true ")
    assert stack.manager.poll() is None
    stack.manager.terminate()
    stack.manager.wait(timeout=10)
    with socket.socket() as probe:
        assert probe.connect_ex(("127.0.0.1", int(env["ZAGENT_PORT"]))) != 0
    subprocess.run([root / "agent", "-test.v"], env=dict(host, ZA46_CHANNEL=str(root / "dispatch")),
                   timeout=80, check=True)
    assert docker(*inspect) == started
    sent = sql(channel, """SELECT ledger,operator_id,message_id,conversation_id,fingerprint
        FROM oit_channel.first_send WHERE attempted AND entry='chat'""")
    got = sql(dict(host, PGDATABASE="inbox"), """SELECT ledger,operator_id,message_id,conversation,fingerprint
        FROM freehand_messages WHERE agent='alice' AND reply='recorded' AND native_session IS NOT NULL""")
    assert len(sent) == 1 and sent == got
    print(REV, "manager stopped, original sandbox, disconnected chat, new business process read only")


if __name__ == "__main__":
    with Fixture() as stack:
        verify(stack)
