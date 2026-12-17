"""#55 platform process restart with a waiting scheduler batch, no approval adapter."""
from contextlib import ExitStack
import json
import subprocess
import time

from replay import docker, environment, login, run, setup, sql, start, wait


class Services(ExitStack):
    """Keep handles only for children started by the replay fixtures."""
    def __init__(self):
        super().__init__()
        self.children = {}

    def enter_context(self, cm):
        if isinstance(cm, subprocess.Popen):
            self.children[cm.args[0]] = cm
        return super().enter_context(cm)


def replay_restart(stack):
    initial = stack.enter_context(Services())
    root, env = environment(initial)
    boxes, control, status = setup(initial, 1, "restart.sh", (root, env))
    restart(stack, initial, root, env, boxes["load0"], control, status)


def restart(stack, initial, root, env, box, control, status, before_stop=None):
    control("load0", dict(action="plan", plan="pending", task="pending"))
    wait(lambda: sql("SELECT state FROM scheduler_batches") == "waiting")
    started = status()
    query = """SELECT id,attempt,state,progress,operation_ref,evidence
               FROM scheduler_batches WHERE plan='pending'"""
    before = sql(query)
    batch, attempt, state, progress, reference, evidence = before.split("|")
    assert (attempt, state, progress, reference, evidence) == ("1", "waiting", "awaiting", "", "")
    management = initial.children[root / "zagent"]
    scheduler = initial.children[root / "zagent-scheduler"]
    assert management.poll() is None and scheduler.poll() is None

    if before_stop:
        before_stop()
    trigger = time.monotonic()
    management.terminate()
    scheduler.terminate()
    management.wait(timeout=120)
    scheduler.wait(timeout=120)

    host = start(stack, management.args, env=env)
    worker = start(stack, scheduler.args)

    def ready():
        assert host.poll() is None and worker.poll() is None
        return login(env)("/status")["startedAt"] != started

    wait(ready, 120)
    management_ms = (time.monotonic() - trigger) * 1000
    # A control process alone cannot prove that the scheduler loop recovered.
    control("load0", dict(action="plan", plan="probe", task="probe"))
    wait(lambda: docker("exec", box, "sh", "-c", "test ! -f empty || echo yes") == "yes", 120)
    assert sql(query) == before
    probe = sql("SELECT id FROM scheduler_batches WHERE plan='probe' AND state='done' AND attempt=1")
    phases = sql("SELECT id,phase FROM trace ORDER BY seq").splitlines()
    assert phases == [f"{batch}|queued", f"{batch}|running", f"{batch}|waiting",
                      f"{probe}|queued", f"{probe}|running", f"{probe}|done"]
    assert docker("exec", box, "cat", "checkpoint") == batch
    assert docker("exec", box, "cat", "ledger") == probe
    assert host.poll() is None and worker.poll() is None
    elapsed = (time.monotonic() - trigger) * 1000
    print(json.dumps(dict(scheduler_only=True, waiting_id=int(batch), attempt=int(attempt), state=state,
                          progress=progress, phases=phases,
                          probe_id=int(probe), management_ms=round(management_ms, 3),
                          restored_ms=round(elapsed, 3), within_120s=elapsed <= 120000)), flush=True)
    assert elapsed <= 120000
    return batch, probe


if __name__ == "__main__":
    run(replay_restart)
