"""Bounded #55 scheduler replay on an empty, dedicated engine. No business traffic."""
from contextlib import ExitStack
from functools import partial
import json
import math
import os
from pathlib import Path
import subprocess
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from freehand.quota import management
from scheduler.acceptance import client, command, docker, http, sql, wait


def environment(stack):
    assert not docker("ps", "-aq"), "requires empty engine"
    return management(stack, ZAGENT_SOCKET=os.environ["ZAGENT_SOCKET"],
                      ZAGENT_IMAGE=os.environ["ZAGENT_IMAGE"])


def login(env):
    api = partial(http, port=int(env["ZAGENT_PORT"]))
    token = api("/sessions", dict(operator="admin", password=env["ZAGENT_PASSWORD"]))["token"]
    return partial(api, token=token)


def start(stack, args, env=None):
    proc = stack.enter_context(subprocess.Popen(args, env=env))
    stack.callback(proc.terminate)
    return proc


def setup(stack, size, script, instance=None):
    root, env = instance or environment(stack)
    binary = root / "zagent-scheduler"
    command("go", "build", "-o", binary, "./cmd/zagent-scheduler")
    # Keep management secrets out of scheduler, Docker and SQL subprocesses.
    os.environ.clear()
    os.environ.update({k: env[k] for k in ("PATH", "ZAGENT_SOCKET", "PGHOST", "PGUSER", "PGDATABASE")})
    os.environ["LC_ALL"] = "C"
    api = login(env)

    def govern(action, **body):
        api("/governance/" + action, body)

    govern("create", kind="user", id="owner")
    govern("template", name="schedule", rules={"tool:scheduler": "allow"})
    boxes = {}
    for i in range(size):
        agent = f"load{i}"
        govern("create", kind="dedicated", id=agent, owner="owner", department="test")
        govern("activate", agent=agent, enabled=True)
        govern("assign", scope="agent:" + agent, template="schedule")
        path = "/sandboxes/" + agent
        api(path, dict(cpus=1, memoryMiB=128), want=201)
        boxes[agent] = api(path)["id"]
        stack.callback(docker, "rm", "-fv", boxes[agent])

    proc = start(stack, [binary, *client(script)])
    wait(lambda: sql("SELECT to_regclass('scheduler_agents')") == "scheduler_agents")
    # Observe transitions in the private database without changing queue rows.
    sql("""
    CREATE TABLE trace(seq bigint GENERATED ALWAYS AS IDENTITY, id bigint, phase text,
                       observed timestamptz DEFAULT clock_timestamp());
    CREATE FUNCTION observe() RETURNS trigger LANGUAGE plpgsql AS $$
    BEGIN
      IF TG_OP='INSERT' OR NEW.state<>OLD.state THEN
        INSERT INTO trace(id,phase) VALUES(NEW.id,NEW.state);
      END IF;
      RETURN NULL;
    END $$;
    CREATE TRIGGER observe AFTER INSERT OR UPDATE OF state ON scheduler_batches
      FOR EACH ROW EXECUTE FUNCTION observe();
    """)

    def control(agent, *requests):
        result = subprocess.check_output([binary, "-control", agent], text=True,
                                         input="".join(json.dumps(q) + "\n" for q in requests))
        assert [json.loads(line)["code"] for line in result.splitlines()] == [200] * len(requests)

    def services():
        assert proc.poll() is None
        return api("/status")["startedAt"]

    return boxes, control, services


def replay(stack):
    boxes, control, _ = setup(stack, 10, "load.sh")

    def schedule(plans):
        # Give the control requests a common release time before any task is due.
        at = json.loads(sql("SELECT to_json(clock_timestamp()+interval '2 seconds')"))
        for agent, tasks in plans.items():
            control(agent, *(dict(action="plan", plan=p, task=p, priority=level, at=at)
                             for p, level in tasks))
        assert sql(f"SELECT clock_timestamp() < '{at}'::timestamptz") == "t"

    def count(n, where):
        wait(lambda: sql("SELECT count(*) FROM scheduler_batches WHERE " + where) == str(n), 30)

    def release(name):
        for box in boxes.values():
            docker("exec", box, "touch", name)

    assert sql("SELECT capacity FROM scheduler_host") == "10"
    schedule({a: [("rated", "normal")] for a in boxes})
    count(10, "state='running' AND plan='rated'")
    release("rated")
    count(10, "state='done'")
    schedule({"load0": [(p, "normal") for p in ("single", "second", "third")]})
    count(1, "state='running' AND progress='serial'")
    count(2, "state='queued'")
    assert sql("SELECT slots FROM scheduler_agents WHERE agent='load0'") == "1"
    for agent in boxes:
        control(agent, dict(action="configure", slots=2))
    docker("exec", boxes["load0"], "touch", "pair")
    count(1, "state='running' AND progress='dual'")
    count(2, "state='running'")
    count(1, "state='queued'")
    docker("exec", boxes["load0"], "touch", "finish")
    count(13, "state='done'")

    schedule({a: [("busy", "normal")] for a in boxes})
    count(10, "state='running' AND plan='busy'")
    # Every Agent has a spare slot. Only the host ceiling can block these claims.
    levels = [("background", "urgent"), ("normal", "interactive"), ("urgent", "urgent")]
    schedule({a: list(zip(("first", "next"), levels[i % len(levels)]))
              for i, a in enumerate(boxes)})
    count(20, "state='queued' AND attempt=0")
    assert sql("SELECT count(*) FROM scheduler_agents WHERE slots=2") == "10"
    release("probe")
    count(10, "state='running' AND progress='full'")
    release("release")
    count(43, "state='done'")
    report(boxes)


def report(boxes):
    rows = json.loads(sql("""
    SELECT json_agg(r ORDER BY claim_seq) FROM (
      SELECT b.agent,b.plan,b.id,b.attempt,b.evidence,b.scheduled,p.priority,
        array_agg(phase ORDER BY seq) AS phases,
        min(seq) AS queue_seq,
        min(seq) FILTER (WHERE phase='running') AS claim_seq,
        max(seq) AS done_seq,
        extract(epoch FROM (min(observed)-b.scheduled))*1000 AS dispatch_ms,
        extract(epoch FROM (min(observed) FILTER (WHERE phase='running')-min(observed)))*1000 AS queue_ms,
        extract(epoch FROM (max(observed)-b.scheduled))*1000 AS total_ms
      FROM scheduler_batches b JOIN scheduler_plans p USING(agent,plan) JOIN trace USING(id) GROUP BY b.id,p.priority
    ) r
    """))
    assert len(rows) == 43
    for r in rows:
        assert r["phases"] == ["queued", "running", "done"] and r["attempt"] == 1, r
        assert r["evidence"] == f"ledger-{r['id']}", r
        assert 0 <= r["dispatch_ms"] and 0 <= r["queue_ms"] <= r["total_ms"], r
    for i, (agent, box) in enumerate(boxes.items()):
        jobs = [r for r in rows if r["agent"] == agent]
        expected = ["rated"] + (["single", "second", "third"] if i == 0 else []) + ["busy"]
        expected += ["first", "next"] if i % 3 == 2 else ["next", "first"]
        assert [r["plan"] for r in jobs] == expected, jobs
        ledger = docker("exec", box, "cat", "ledger").splitlines()
        assert ledger == [str(r["id"]) for r in sorted(jobs, key=lambda r: r["done_seq"])], jobs

    def p95(plans, field):
        samples = sorted(r[field] for r in rows if r["plan"] in plans)
        return samples[math.ceil(.95 * len(samples)) - 1]

    print(json.dumps(dict(scheduler_only=True, rated_total_p95_ms=p95(["rated"], "total_ms"),
                          excess_queue_p95_ms=p95(["first", "next"], "queue_ms"), batches=rows)))


def run(scenario):
    if not __debug__:
        sys.exit("assertions required")
    with ExitStack() as stack:
        scenario(stack)


if __name__ == "__main__":
    run(replay)
