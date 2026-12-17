"""Run only inside the disposable za55rated VM with the guest fixture."""
from datetime import datetime
import json
import os
from pathlib import Path
import time

from replay import attach, command, docker, exercise, http, p95, report, run, sql, start, wait


def used(path):
    fs = os.statvfs(path)
    return (fs.f_blocks - fs.f_bfree) * fs.f_frsize


def machine():
    begin = time.time_ns()
    with open("/proc/stat") as stats:
        user, nice, system, _, _, irq, softirq, steal = map(int, stats.readline().split()[1:9])
    ticks = user + nice + system + irq + softirq + steal
    memory = dict(line.split()[:2] for line in Path("/proc/meminfo").read_text().splitlines())
    disk = used("/") + used("/mnt/lima-colima-za55rated")
    return dict(mid_ns=(begin + time.time_ns()) // 2, disk_bytes=disk,
                memory_bytes=(int(memory["MemTotal:"]) - int(memory["MemAvailable:"])) * 1024,
                cpu_ns=ticks * 10**9 // os.sysconf("SC_CLK_TCK"))


def periodic(box, control, sample):
    def until(condition):
        def check():
            result = sql("SELECT " + condition + " FROM scheduler_batches WHERE plan='period'")
            sample()
            return result == "t"
        wait(check, 25)

    control("load0", dict(action="plan", plan="period", text="每4秒 核对合成记录"))
    until("count(*)=3 AND count(*) FILTER (WHERE state='running')=2 "
          "AND count(*) FILTER (WHERE state='queued' AND attempt=0)=1")
    docker("exec", box, "touch", "probe-period")
    until("bool_or(progress='parallel')")
    docker("exec", box, "touch", "complete-period")
    until("count(*)=3 AND bool_and(state='done')")
    control("load0", dict(action="cancel", plan="period"))


def rated(stack):
    assert command("hostname", "-s") == "colima-za55rated"
    env = dict(line.split("=", 1) for line in Path("manager.env").read_text().splitlines())
    env.update(PATH=str(Path("kit").resolve()) + ":" + os.environ["PATH"],
               PGHOST=str(Path("socket").resolve()), PGUSER="postgres", PGDATABASE="postgres",
               ZAGENT_SOCKET="/var/run/docker.sock")
    start(stack, ["kit/zagent"], env)

    def ready():
        http("/status", want=401)
        return True

    wait(ready)
    boxes, control, _ = attach(stack, 10, "load.sh", "kit/zagent-scheduler", env)
    assert docker("inspect", "-f", "{{.State.Status}}", *boxes.values()).splitlines() == ["created"] * 10
    samples = [machine()]

    def sample():
        samples.append(machine())

    exercise(boxes, control, sample)
    periodic(boxes["load0"], control, sample)
    result = report(boxes, samples, periodic=True)
    launches = docker("inspect", "-f", "{{.State.StartedAt}}", *boxes.values()).splitlines()
    started = dict(zip(boxes, map(datetime.fromisoformat, launches), strict=True))
    cold = []
    periods = []
    for row in result["batches"]:
        due = datetime.fromisoformat(row.pop("scheduled"))
        if row["plan"] == "rated":
            trigger = row["dispatch_ms"] + row["queue_ms"]
            launch = (started[row["agent"]] - due).total_seconds() * 1000
            assert row["dispatch_ms"] <= launch <= trigger
            row["launch_ms"] = launch
            cold.append(trigger)
        elif row["plan"] == "period":
            periods.append(row)
    first, second, third = periods
    for a, b in zip(periods, periods[1:]):
        assert round(b["scheduled_ms"] - a["scheduled_ms"], 3) == 4000
    assert second["claim_seq"] < third["queue_seq"] < first["done_seq"] < third["claim_seq"]
    result.update(vcpus=os.cpu_count(), cold_trigger_p95_ms=p95(cold))
    print(json.dumps(result))
    assert result["cold_trigger_p95_ms"] <= 30000


if __name__ == "__main__":
    run(rated)
