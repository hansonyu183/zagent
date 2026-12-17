"""Rated AB reads. The independent Go harness owns all OIT credentials."""
import json
import time

from confirmation import launch
from replay import attach, batches, cold_starts, docker, p95, run, sql, wait


def query(stack):
    root, env = launch(stack)
    boxes, control, _ = attach(stack, 10, "receipt.sh", root / "zagent-scheduler", env, receipts=True)
    assert docker("inspect", "-f", "{{.State.Status}}", *boxes.values()).splitlines() == ["created"] * 10
    origin = time.time_ns()
    at = json.loads(sql("SELECT to_json(clock_timestamp()+interval '2 seconds')"))
    for i, agent in enumerate(boxes):
        control(agent, dict(action="plan", plan="rated", task=f"AB-{10+i}", at=at))
    assert sql(f"SELECT clock_timestamp() < '{at}'::timestamptz") == "t"
    wait(lambda: sql("SELECT count(*) FROM scheduler_batches WHERE state='running' AND progress='ready'") == "10")
    print(json.dumps(boxes), flush=True)
    wait(lambda: sql("SELECT count(*) FROM scheduler_batches WHERE state='done'") == "10", 30)
    rows = batches(origin)
    assert all(row["scheduled"] == at and row["plan"] == "rated" for row in rows)
    cold_starts(boxes, rows)
    assert sorted(r["agent"] for r in rows) == sorted(boxes)
    for row in rows:
        agent = row["agent"]
        assert docker("exec", boxes[agent], "cat", "ledger") == str(row["id"])
        row["reply"] = json.loads(docker("exec", boxes[agent], "cat", "result"))
    elapsed = p95(r["total_ms"] for r in rows)
    print(json.dumps(dict(batches=rows, p95_ms=elapsed)), flush=True)
    assert elapsed <= 15000


if __name__ == "__main__":
    run(query)
