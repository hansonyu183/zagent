"""Finite trusted-host consumer for the isolated #44 scheduler acceptance."""

import json
import os
import subprocess
from concurrent.futures import ThreadPoolExecutor
from threading import Lock

from tests.freehand import configuration, history, restore
from tests.freehand.acceptance import docker
from tests.recovery.s3 import command, service
from tests.scheduler.acceptance import wait


def managed(stack, root):
    assert not docker("ps", "-aq")
    command("go", "build", "-o", str(root) + "/", "./cmd/zagent", "./cmd/zagent-scheduler")
    image = docker("image", "inspect", "-f", "{{.Id}}", "za44:native")
    with restore.management(root, os.environ["ZAGENT_SOCKET"], "postgres", image) as http:
        cid = restore.managed_sandbox(http, stack)
        http("/governance/template", {"name": "schedule", "rules": {"tool:scheduler": "allow"}})
        http("/governance/assign", {"scope": "agent:" + restore.AGENT, "template": "schedule"})
    configuration.upload_capture(cid, "/tmp")
    history.prepare(cid)
    return cid


def verify(root, ctl, sql, ask, sync, checkpoint, messages, cid):
    scheduler = root / "zagent-scheduler"
    agent = restore.AGENT
    sid = ask(agent, messages[0])
    quiet = Lock()

    def control(action, **params):
        raw = subprocess.check_output(
            [scheduler, "-control", agent],
            input=json.dumps({"action": action, **params}),
            text=True,
            timeout=10,
        )
        reply = json.loads(raw)
        assert reply["code"] == 200, (action, reply["code"])
        return reply.get("data")

    def collect():
        batch = control("claim")
        if batch is None:
            return False
        assert batch["Plan"] == "history" and batch["State"] == "running"
        with quiet:
            added = sync(agent, sid)
        assert added is not None
        control("done", id=batch["ID"], attempt=batch["Attempt"], evidence=f"added-{added}")
        return True

    def consume():
        for _ in range(3):
            wait(collect)

    # The isolated queue has a single trusted host consumer. No sandbox client competes for claims.
    with service(scheduler, "true"), ThreadPoolExecutor(1) as pool:
        wait(lambda: sql("SELECT to_regclass('scheduler_plans');") == "scheduler_plans")
        control("plan", plan="history", task="sync", period=3)
        work = pool.submit(consume)
        wait(lambda: sql("SELECT count(*) FROM turns;") == "1")
        with quiet:
            assert ask(agent, messages[1], sid) == sid
        work.result()

    previous = checkpoint(agent, sid)
    assert previous[0] == 2
    subprocess.run([*ctl, "-l", root / "pg.log", "restart"], check=True)
    assert checkpoint(agent, sid) == previous
    assert ask(agent, messages[2], sid) == sid
    wait(lambda: sql("SELECT next_at <= now() FROM scheduler_plans;") == "t")
    with service(scheduler, "true"):
        wait(collect)
        control("cancel", plan="history")

    batches = sql("""
        SELECT id, attempt, evidence, extract(epoch FROM scheduled-min(scheduled) OVER ())::int
        FROM scheduler_batches WHERE state='done' ORDER BY scheduled;
    """)
    assert batches.splitlines() == ["1|1|added-1|0", "2|1|added-1|3", "3|1|added-0|6", "4|1|added-1|9"], (
        batches
    )
    rows, cursor = history.delta(cid, sid, approved=messages)
    assert checkpoint(agent, sid) == cursor
    assert json.loads(sql("SELECT json_agg(body ORDER BY n) FROM turns;")) == rows
    print("scheduled batches after restart", batches, "stored turns", cursor[0])
