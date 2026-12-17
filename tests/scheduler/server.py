"""Guest checks for #55. The external controller owns the VM and the stopwatch."""
import json
import os
from pathlib import Path
import sys

from replay import client, command, control, docker, login, observe, provision, sql, wait

binary = "kit/zagent-scheduler"
agent = "load0"


def guest_env():
    public = dict(PATH=str(Path("kit").resolve()) + ":" + os.environ["PATH"],
                  PGHOST=str(Path("socket").resolve()), PGUSER="postgres", PGDATABASE="postgres",
                  ZAGENT_SOCKET="/var/run/docker.sock")
    manager = dict(line.split("=", 1) for line in Path("manager.env").read_text().splitlines())
    return public, manager


def before(api):
    observe()
    box = provision(api, 1)[agent]
    control(binary, agent, dict(action="plan", plan="stop", task="stop"))
    wait(lambda: sql("SELECT progress FROM scheduler_batches") == "prepared")
    original = int(sql("""
        SELECT id FROM scheduler_batches JOIN scheduler_agents USING(agent)
        WHERE agent='load0' AND state='running' AND attempt=1 AND lease_seconds=60
          AND expires>now() AND operation_ref=''
    """))
    assert docker("exec", box, "cat", "checkpoint") == str(original)
    control(binary, agent, dict(action="plan", plan="watch", text="每4秒 核对合成记录"))
    first = int(sql("""
        SELECT (extract(epoch FROM next_at)*1000000)::bigint FROM scheduler_plans
        WHERE plan='watch' AND period_seconds=4 AND next_at>now()
    """))
    return dict(box=box, original=original, first=first)


def after(snapshot):
    # Freeze only future occurrences once the queue has caught up.
    def caught_up():
        return sql("""
            SELECT next_at>clock_timestamp()+interval '1 second'
              AND EXISTS (SELECT FROM scheduler_batches WHERE plan='watch')
              AND NOT EXISTS (SELECT FROM scheduler_batches WHERE state<>'done')
            FROM scheduler_plans WHERE plan='watch'
        """) == "t"

    wait(caught_up, 300)
    end = int(sql("SELECT (extract(epoch FROM now())*1000000)::bigint"))
    control(binary, agent, dict(action="cancel", plan="watch"))
    rows = json.loads(sql("""
        SELECT json_agg(r ORDER BY due) FROM (
          SELECT b.id,b.plan,b.attempt,b.operation_ref,b.evidence,
            (extract(epoch FROM scheduled)*1000000)::bigint AS due,
            scheduled<pg_postmaster_start_time() AS missed,
            bool_and(observed>=pg_postmaster_start_time()) AS new,
            array_agg(phase ORDER BY seq) AS phases
          FROM scheduler_batches b LEFT JOIN trace USING(id) GROUP BY b.id
        ) r
    """))
    original, *ticks = rows
    assert original["id"] == snapshot["original"] and original["attempt"] == 3
    assert original["operation_ref"] == "entry-" + str(original["id"])
    assert original["phases"] == ["queued", "running", "verify", "checking", "queued", "running", "done"]
    assert all(r["plan"] == "watch" and r["attempt"] == 1 and r["new"]
               and r["phases"] == ["queued", "running", "done"] for r in ticks)
    assert all(r["evidence"] == "ledger-" + str(r["id"]) for r in rows)
    assert [r["due"] for r in ticks] == list(range(snapshot["first"], end+1, 4000000))
    missed = sum(r["missed"] for r in ticks)
    assert missed > 0
    box = snapshot["box"]
    assert docker("exec", box, "cat", "checkpoint") == str(original["id"])
    ledger = docker("exec", box, "cat", "ledger").splitlines()
    assert ledger == [str(r["id"]) for r in rows]
    return dict(missed=missed, ticks=len(ticks), phases=original["phases"], ledger=ledger)


if __name__ == "__main__":
    mode, = sys.argv[1:]
    if mode == "worker":
        os.execv(binary, [binary, *client("stop.sh")])
    if not __debug__ or mode not in ("before", "after"):
        sys.exit("run before/after with assertions enabled")
    public, env = guest_env()
    os.environ.update(public)
    boot = Path("/proc/sys/kernel/random/boot_id").read_text().strip()
    if mode == "after":
        prior = json.loads(sys.stdin.read())
        assert boot != prior["boot"]

    def ready():
        global api, started
        api = login(env)
        started = api("/status")["startedAt"]
        return started

    wait(ready, 300)
    current = dict(boot=boot, manager=started, pg=sql("SELECT pg_postmaster_start_time()"))
    if mode == "before":
        current.update(before(api))
    else:
        assert all(current[k] != prior[k] for k in ("manager", "pg"))
        current.update(after(prior))
        assert api("/sandboxes/" + agent)["id"] == prior["box"]
    assert command("systemctl", "--user", "is-active", "za55-manager", "za55-worker").splitlines() == ["active"] * 2
    print(json.dumps(current))
