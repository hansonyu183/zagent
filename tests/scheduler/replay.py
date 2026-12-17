"""Bounded #55 scheduler replay on an empty, dedicated engine. No business traffic."""
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from datetime import datetime
from functools import partial
import json
import math
import os
from pathlib import Path
import subprocess
import sys
import time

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


def provision(api, size, stack=None, *, receipts=False, owner=None):
    def govern(action, **body):
        api("/governance/" + action, body)

    # A supplied collaboration owner already has the fixture's schedule template.
    if owner is None:
        rules = {"tool:scheduler": "allow"}
        if receipts:
            rules["tool:oit"] = "allow"
        else:
            owner = "owner"
            govern("create", kind="user", id=owner)
        govern("template", name="schedule", rules=rules)
    boxes = {}
    for i in range(size):
        agent = f"load{i}"
        if receipts:
            govern("create", kind="user", id=agent, ledger="west", operator=agent)
        else:
            govern("create", kind="dedicated", id=agent, owner=owner, department="test")
        govern("activate", agent=agent, enabled=True)
        govern("assign", scope="agent:" + agent, template="schedule")
        path = "/sandboxes/" + agent
        api(path, dict(cpus=1, memoryMiB=128), want=201)
        boxes[agent] = api(path)["id"]
        if stack is not None:
            stack.callback(docker, "rm", "-fv", boxes[agent])
    return boxes


def observe():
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


def control(binary, agent, *requests):
    result = subprocess.check_output([binary, "-control", agent], text=True,
                                     input="".join(json.dumps(q) + "\n" for q in requests))
    assert [json.loads(line)["code"] for line in result.splitlines()] == [200] * len(requests)


def setup(stack, size, script, instance=None):
    root, env = instance or environment(stack)
    binary = root / "zagent-scheduler"
    command("go", "build", "-o", binary, "./cmd/zagent-scheduler")
    return attach(stack, size, script, binary, env)


def isolate(env):
    # Keep management secrets out of scheduler, Docker and SQL subprocesses.
    os.environ.clear()
    os.environ.update({k: env[k] for k in ("PATH", "ZAGENT_SOCKET", "PGHOST", "PGUSER", "PGDATABASE")})
    os.environ.update({k: env[k] for k in ("PGPORT", "PGPASSWORD") if k in env})
    os.environ["LC_ALL"] = "C"


def attach(stack, size, script, binary, env, *, receipts=False, owner=None):
    isolate(env)
    api = login(env)
    boxes = provision(api, size, stack, receipts=receipts, owner=owner)
    proc = start(stack, [binary, *client(script)])
    wait(lambda: sql("SELECT to_regclass('scheduler_agents')") == "scheduler_agents")
    observe()

    def services(agent=None):
        assert proc.poll() is None
        if agent is not None:
            return api("/sandboxes/" + agent)
        return api("/status")["startedAt"]

    return boxes, partial(control, binary), services


def replay(stack):
    boxes, control, services = setup(stack, 10, "load.sh")
    pool = stack.enter_context(ThreadPoolExecutor(max_workers=5))
    samples = []

    def sample():
        # Bracket each sweep on the same host clock as the private PostgreSQL trace.
        begin = time.time_ns()
        stats = list(pool.map(services, boxes))
        end = time.time_ns()
        for box, row in zip(boxes.values(), stats):
            assert row["id"] == box and row["status"] in ("created", "running")
        samples.append(dict(mid_ns=(begin + end) // 2, span_ms=(end - begin) / 1e6,
                            cpu_ns=sum(r["cpuUsageNS"] for r in stats),
                            memory_bytes=sum(r["memoryBytes"] for r in stats)))

    exercise(boxes, control, sample)
    print(json.dumps(report(boxes, samples)))


def exercise(boxes, control, sample):
    def schedule(plans):
        # Give the control requests a common release time before any task is due.
        at = json.loads(sql("SELECT to_json(clock_timestamp()+interval '2 seconds')"))
        for agent, tasks in plans.items():
            control(agent, *(dict(action="plan", plan=p, task=p, priority=level, at=at)
                             for p, level in tasks))
        assert sql(f"SELECT clock_timestamp() < '{at}'::timestamptz") == "t"

    def count(n, where):
        def observed():
            matched = sql("SELECT count(*) FROM scheduler_batches WHERE " + where) == str(n)
            sample()
            return matched

        wait(observed, 30)

    def release(name):
        for i, box in enumerate(boxes.values()):
            if i == len(boxes) // 2:
                sample()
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


def batches(origin):
    rows = json.loads(sql(f"""
    SELECT json_agg(r ORDER BY claim_seq) FROM (
      SELECT b.agent,b.plan,b.id,b.attempt,b.evidence,b.scheduled,p.priority,
        extract(epoch FROM b.scheduled)*1000 - {origin}/1000000.0 AS scheduled_ms,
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
    for r in rows:
        assert r["phases"] == ["queued", "running", "done"] and r["attempt"] == 1, r
        assert r["evidence"] == f"ledger-{r['id']}", r
        assert 0 <= r["dispatch_ms"] and 0 <= r["queue_ms"] <= r["total_ms"], r
    return rows


def report(boxes, samples, periodic=False):
    origin = samples[0]["mid_ns"]
    rows = batches(origin)
    assert len(rows) == (46 if periodic else 43)
    for i, (agent, box) in enumerate(boxes.items()):
        jobs = [r for r in rows if r["agent"] == agent]
        expected = ["rated"] + (["single", "second", "third"] if i == 0 else []) + ["busy"]
        expected += ["first", "next"] if i % 3 == 2 else ["next", "first"]
        if periodic and i == 0:
            expected += ["period"] * 3
        assert [r["plan"] for r in jobs] == expected, jobs
        ledger = docker("exec", box, "cat", "ledger").splitlines()
        assert ledger == [str(r["id"]) for r in sorted(jobs, key=lambda r: r["done_seq"])], jobs

    align(samples, rows, origin)
    return dict(scheduler_only=True, resources=samples, batches=rows,
                rated_total_p95_ms=p95(r["total_ms"] for r in rows if r["plan"] == "rated"),
                excess_queue_p95_ms=p95(r["queue_ms"] for r in rows if r["plan"] in ("first", "next")))


def cold_starts(boxes, rows):
    launches = docker("inspect", "-f", "{{.State.StartedAt}}", *boxes.values()).splitlines()
    starts = dict(zip(boxes, map(datetime.fromisoformat, launches), strict=True))
    for row in rows:
        due = datetime.fromisoformat(row.pop("scheduled"))
        if row["plan"] == "rated":
            launch = (starts[row["agent"]] - due).total_seconds() * 1000
            assert row["dispatch_ms"] <= launch <= row["dispatch_ms"] + row["queue_ms"]
            row["launch_ms"] = round(launch, 3)


def p95(values):
    ordered = sorted(values)
    return ordered[math.ceil(.95 * len(ordered)) - 1]


def align(samples, rows, origin):
    previous = None
    for sample in samples:
        at = (sample.pop("mid_ns") - origin) / 1e6
        sample.update(at_ms=at, queued=0, running=0, cpu_pct=None)
        if previous:
            delta = sample["cpu_ns"] - previous["cpu_ns"]
            assert delta >= 0 and at > previous["at_ms"]
            interval_ns = (at - previous["at_ms"]) * 1e6
            sample["cpu_pct"] = round(100 * delta / interval_ns, 3)
        previous = sample
        for batch in rows:
            elapsed = at - batch["scheduled_ms"]
            if batch["dispatch_ms"] <= elapsed < batch["total_ms"]:
                phase = "queued" if elapsed < batch["dispatch_ms"] + batch["queue_ms"] else "running"
                sample[phase] += 1

    full = [s for s in samples if s["running"] == 10 and s["memory_bytes"] > 0 and s["cpu_ns"] > 0]
    rated_end = max(r["scheduled_ms"] + r["total_ms"] for r in rows if r["plan"] == "rated")
    assert any(s["at_ms"] < rated_end for s in full), "missing rated sample"
    assert any(s["queued"] == 20 for s in full), "missing excess sample"


def run(scenario):
    if not __debug__:
        sys.exit("assertions required")
    with ExitStack() as stack:
        scenario(stack)


if __name__ == "__main__":
    run(replay)
