"""Restart only the two private services. The approval driver owns the decision."""
import json
import os

from confirmation import launch
from replay import attach, client, docker, isolate, login, observe, p95, provision, run, sql, start, wait
from restart import Services, restart


def platform(stack):
    initial = stack.enter_context(Services())
    root, env = launch(initial)
    if os.environ["ZA55_MODE"] == "delivery":
        isolate(env)
        boxes = provision(login(env), 10, stack, owner="bob")
        observe()
        print('"ready"', flush=True)
        assert input() == "dispatch"
        assert docker("inspect", "-f", "{{.State.Status}}", *boxes.values()).splitlines() == ["created"] * 10
        start(stack, [root / "zagent-scheduler", *client("restart.sh")])
        wait(lambda: sql("SELECT count(*) FROM scheduler_batches WHERE state='waiting'") == "10", 30)
        print('"parked"', flush=True)
        origin = int(input())
        reviewed = json.loads(input())
        rows = json.loads(sql(f"""
          SELECT json_agg(r ORDER BY agent) FROM (
            SELECT b.agent,b.id,extract(epoch FROM t.observed)*1000-{origin}/1000.0 AS delivery_ms
            FROM scheduler_batches b JOIN trace t ON t.id=b.id AND t.phase='waiting'
            JOIN collaboration_requests r ON r.task_id=b.collaboration_id AND r.responder=b.agent
            WHERE b.state='waiting' AND b.attempt=1 AND r.state='pending' AND r.requester='buyer'
          ) r"""))
        assert sorted(r["agent"] for r in rows) == sorted(boxes)
        for row in rows:
            row["review_ms"] = reviewed[row["agent"]]
            assert 0 < row["delivery_ms"] <= row["review_ms"]
            assert docker("exec", boxes[row["agent"]], "cat", "checkpoint") == str(row["id"])
        delivery = p95(r["delivery_ms"] for r in rows)
        review = p95(r["review_ms"] for r in rows)
        print(json.dumps(dict(rows=rows, delivery_p95_ms=delivery, review_p95_ms=review)), flush=True)
        assert delivery <= 3000 and review <= 5000
        return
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
