"""Run only the #55 one-sandbox link recovery replay."""
from contextlib import ExitStack
import json
from pathlib import Path
import sys

from replay import docker, setup, sql, wait


def replay_network(stack):
    boxes, control = setup(stack, 1, "network.sh")
    box = boxes["load0"]
    assert docker("inspect", "-f", "{{.HostConfig.NetworkMode}}", box) == "none"
    control("load0", dict(action="plan", plan="link", task="link"))
    wait(lambda: sql("SELECT state FROM scheduler_batches") == "running")
    docker("exec", "-d", box, "sh", "-ec", Path(__file__).with_name("link.sh").read_text())

    def probe(port):
        return docker("exec", box, "sh", "-c", f"echo ping | nc -w 1 127.0.0.1 {port} || :")

    wait(lambda: sql("SELECT progress FROM scheduler_batches") == "online")
    batch = int(sql("SELECT id FROM scheduler_batches"))
    assert probe(18552) == "synthetic"
    docker("exec", box, "touch", "cut")
    wait(lambda: sql("SELECT state,attempt,network_count,progress FROM scheduler_batches")
         == "queued|1|1|interrupted")
    assert not probe(18552) and probe(18551) == "synthetic"
    docker("exec", box, "sh", "-ec", "test ! -e ledger")

    # Bracket availability with the same clock used by the transition trace.
    start = sql("SELECT clock_timestamp()")
    docker("exec", box, "touch", "reconnect")
    wait(lambda: probe(18552) == "synthetic")
    ready = sql("SELECT clock_timestamp()")
    wait(lambda: sql("SELECT state FROM scheduler_batches") == "done", 60)
    result = json.loads(sql(f"""
    SELECT row_to_json(r) FROM (
      SELECT b.id,b.attempt,b.network_count,b.operation_ref,b.evidence,
        array_agg(phase ORDER BY seq) AS phases,
        extract(epoch FROM (max(observed) FILTER (WHERE phase='running')-'{ready}'::timestamptz))*1000 AS resume_ms,
        extract(epoch FROM (max(observed)-'{ready}'::timestamptz))*1000 AS done_ms,
        extract(epoch FROM (max(observed)-'{start}'::timestamptz))*1000 AS upper_ms
      FROM scheduler_batches b JOIN trace USING(id) GROUP BY b.id
    ) r
    """))
    assert result["id"] == batch and result["attempt"] == 2 and result["network_count"] == 1
    assert result["phases"] == ["queued", "running", "queued", "running", "done"]
    assert 0 <= result["resume_ms"] <= result["done_ms"] <= result["upper_ms"] <= 60000
    assert result["operation_ref"] == f"entry-{batch}" and result["evidence"] == f"ledger-{batch}"
    assert docker("exec", box, "cat", "ledger").splitlines() == [str(batch)]
    print(json.dumps(result))


if __name__ == "__main__":
    if not __debug__:
        sys.exit("assertions required")
    with ExitStack() as stack:
        replay_network(stack)
