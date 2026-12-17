"""Restart only the two private services. The approval driver owns the decision."""
import json

from confirmation import launch
from replay import attach, docker, run, sql, wait
from restart import Services, restart


def platform(stack):
    initial = stack.enter_context(Services())
    root, env = launch(initial)
    boxes, control, status = attach(initial, 1, "restart.sh", root / "zagent-scheduler", env, owner="bob")
    box = boxes["load0"]

    def pending():
        print('"ready"', flush=True)
        assert input() == "restart"

    restart(stack, initial, root, env, box, control, status, pending)
    assert input() == "approved"
    batch = docker("exec", box, "cat", "checkpoint")
    control("load0", dict(action="resume", id=int(batch), attempt=1))
    wait(lambda: sql("SELECT state FROM scheduler_batches WHERE plan='pending'") == "done")
    phases = sql(f"SELECT phase FROM trace WHERE id={int(batch)} ORDER BY seq").splitlines()
    assert phases == ["queued", "running", "waiting", "queued", "running", "done"]
    probe = sql("SELECT id FROM scheduler_batches WHERE plan='probe'")
    assert docker("exec", box, "cat", "ledger").splitlines() == [probe, batch]
    assert sql("SELECT attempt,evidence FROM scheduler_batches WHERE plan='pending'") == f"2|ledger-{batch}"
    print(json.dumps(dict(phases=phases, ledger=[probe, batch])), flush=True)


if __name__ == "__main__":
    run(platform)
