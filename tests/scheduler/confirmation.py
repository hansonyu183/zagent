"""Host both services for the AB employee test. Only control signals cross stdio."""
import os
from pathlib import Path
import secrets
import socket

from replay import attach, docker, http, run, start, wait
from restart import Services, restart


def launch(initial, **options):
    root = Path(os.environ["ZA39_BIN"])
    env = {k: os.environ[k] for k in ("PATH", "PGHOST", "PGPORT", "PGUSER", "PGPASSWORD",
                                      "ZAGENT_SOCKET", "ZAGENT_IMAGE")}
    assert not docker("ps", "-aq"), "dedicated empty engine required"
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    env.update(PGDATABASE=os.environ["ZA39_DATABASE"], ZAGENT_PORT=str(port),
               ZAGENT_PASSWORD=secrets.token_hex(24))
    env.update(options)
    start(initial, [root / "zagent"], env)

    def ready():
        http("/status", port=port, want=401)
        return True

    wait(ready)
    return root, env


def platform(stack):
    initial = stack.enter_context(Services())
    root, env = launch(initial, ZAGENT_CONFIRM_SOCKET=os.environ["ZAGENT_CONFIRM_SOCKET"])
    boxes, control, status = attach(initial, 1, "restart.sh", root / "zagent-scheduler", env)

    def pending():
        print('"ready"', flush=True)
        assert input() == "restart"

    restart(stack, initial, root, env, boxes["load0"], control, status, pending)
    # Keep the restarted manager live through decision, consumption and replay.
    assert input() == "finished"


if __name__ == "__main__":
    run(platform)
