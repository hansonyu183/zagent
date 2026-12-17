"""#55: kill only our running sandbox. Leave both host services and the lease alone."""
import json
import sys
import time

from replay import docker, run, setup, sql, wait


def replay_stop(stack):
    boxes, control, services = setup(stack, 1, "stop.sh")
    box = boxes["load0"]
    started = services()
    control("load0", dict(action="plan", plan="stop", task="stop"))

    def state():
        return docker("inspect", "-f", "{{.State.Running}} {{.State.StartedAt}}", box)

    wait(lambda: sql("SELECT progress FROM scheduler_batches") == "prepared")
    before = state()
    assert before.startswith("true ")
    batch, lease, expiry = sql("""
        SELECT id,lease_seconds,extract(epoch FROM expires)
        FROM scheduler_batches JOIN scheduler_agents USING(agent)
        WHERE agent='load0' AND state='running' AND attempt=1 AND expires>clock_timestamp() AND operation_ref=''
    """).split("|")
    assert int(lease) == 60
    # PostgreSQL and this controller use the same host clock, not the VM clock.
    trigger = time.time()
    docker("kill", box)
    killed = time.time()

    def restarted():
        current = state()
        return current.startswith("true ") and current != before

    wait(restarted, 65)
    seen = time.time()
    # Observe past the deadline so a late recovery still leaves a complete report.
    wait(lambda: sql("SELECT state FROM scheduler_batches") == "done", 75)
    result = json.loads(sql(f"""
        SELECT row_to_json(r) FROM (
          SELECT b.id,b.attempt,b.operation_ref,b.evidence,
            array_agg(phase ORDER BY seq) AS phases,
            (extract(epoch FROM min(observed) FILTER (WHERE phase='verify'))-{trigger})*1000 AS verify_ms,
            (extract(epoch FROM min(observed) FILTER (WHERE phase='checking'))-{trigger})*1000 AS checking_ms,
            (extract(epoch FROM max(observed) FILTER (WHERE phase='running'))-{trigger})*1000 AS resume_ms,
            (extract(epoch FROM max(observed))-{trigger})*1000 AS done_ms
          FROM scheduler_batches b JOIN trace USING(id) GROUP BY b.id
        ) r
    """))
    assert result["id"] == int(batch) and result["attempt"] == 3
    assert result["phases"] == ["queued", "running", "verify", "checking", "queued", "running", "done"]
    assert result["operation_ref"] == f"entry-{batch}" and result["evidence"] == f"ledger-{batch}"
    for path in ("checkpoint", "ledger"):
        assert docker("exec", box, "cat", path).splitlines() == [batch]
    assert services() == started
    result.update(lease_seconds=int(lease), lease_remaining_ms=round((float(expiry)-trigger)*1000, 3),
                  kill_return_ms=round((killed-trigger)*1000, 3), restart_seen_ms=round((seen-trigger)*1000, 3))
    assert 0 < result["verify_ms"] <= result["checking_ms"]
    assert result["checking_ms"] <= result["resume_ms"] <= result["done_ms"]
    result["within_60s"] = result["resume_ms"] <= 60000
    print(json.dumps(result), flush=True)
    if not result["within_60s"]:
        sys.exit("sandbox task did not resume within 60 seconds")
    if result["verify_ms"] >= result["lease_remaining_ms"]:
        sys.exit("sandbox restart did not trigger verification before lease expiry")


if __name__ == "__main__":
    run(replay_stop)
