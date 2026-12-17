"""One ten-employee cold chat wave, on an exclusive offline test engine."""
import json
import os
import re
import subprocess
import sys
from pathlib import Path
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from threading import Barrier

from tests.channel.desk import fixture, submit
from tests.freehand.linked import sql
from tests.tools.acceptance import docker


def wave(stack):
    root, host, manager, mapping, inbox, govern, cmd = fixture(stack)
    subprocess.run(["go", "build", "-o", root / "arrival", "tests/scheduler/testdata/arrival.go"], check=True)
    slots = [f"load{i}" for i in range(10)]
    sql(dict(manager, PGDATABASE="ledger"), """INSERT INTO isolated.mup_user
        (user_id,state,is_admin,pwd,user_name,ask_chg_pwd)
        SELECT 'load'||i,state,is_admin,pwd,'Load'||i,ask_chg_pwd FROM isolated.mup_user
        CROSS JOIN generate_series(0,9) i WHERE user_id='worker'""")
    for slot in slots:
        govern("create", id=slot, kind="user", ledger="trial", operator=slot)
    subprocess.run(["go", "test", "-count=1", "-run", "^TestDeskBindings$", "./tests/management"],
                   env=dict(manager, HOME=os.environ["HOME"], ZA55_DESK="1", ZA39_PORT="18737"), check=True)
    boxes = {}
    for slot in slots:
        govern("activate", agent=slot, enabled=True)
        govern("model", agent=slot, key="local", model="probe", rate=2)
        govern("framework", agent=slot, framework="freehand", native={"max_output_tokens": 32}, expectedVersion=0)
        install = [cmd[0], "-agent", slot, "-disk", "256", "-memory", "1024", "-version", "1"]
        cid = json.loads(subprocess.check_output(install, env=host))["containerId"]
        stack.callback(docker, "rm", "-fv", cid)
        boxes[slot] = cid
    docker("stop", "-t", "1", *boxes.values())
    assert docker("inspect", "-f", "{{.HostConfig.NetworkMode}} {{.State.Status}}", *boxes.values()).splitlines() == ["none exited"] * 10
    gate = Barrier(10, timeout=30)

    def measure(master, text):
        request, = re.findall(r'请求键 "([^"]+)"', text)
        gate.wait()
        return json.loads(subprocess.check_output([root / "arrival", request], stdin=master, timeout=65))

    def send(slot):
        return submit(root, host, root / slot, operator=slot,
                      chat="Reply with only the word HELLO. No tools.", measure=measure)

    with ThreadPoolExecutor(10) as pool:
        samples = dict(zip(slots, pool.map(send, slots), strict=True))
    assert max(r["Start"] for r in samples.values()) < min(r["Start"] + r["FirstReply"] for r in samples.values())
    assert sql(manager, """SELECT action,count(*) FROM management_operations
        WHERE action LIKE 'presence/%' AND code=200 GROUP BY action ORDER BY action""") == [
            "presence/status|10", "presence/wake|10"]
    assert sql(mapping, """SELECT operator_id,client_request_id,message_id,conversation_id FROM oit_channel.first_send
        WHERE attempted AND ledger='trial' AND entry='chat' ORDER BY operator_id""") == [
            "|".join([slot, r["Request"], r["Message"], r["Conversation"]]) for slot, r in samples.items()]
    rows = sql(inbox, """SELECT agent,native_session,message_id,conversation,reply FROM freehand_messages
        WHERE ledger='trial' AND operator_id=agent AND turn=1 ORDER BY agent""")
    for slot, row in zip(slots, rows, strict=True):
        r = samples[slot]
        agent, sid, mid, conversation, reply = row.split("|")
        assert reply.strip().upper() == "HELLO"
        assert (agent, mid, conversation, reply) == (slot, r["Message"], r["Conversation"], r["Reply"])
        cid = boxes[slot]
        log = docker("exec", cid, "cat", f"/workspace/.freehand/sessions/{sid}/transcript.json")
        assert [m["content"] for m in json.loads(log)["items"] if m["role"] == "assistant"] == [reply]
        metrics = docker("exec", cid, "python", "-c",
                         "import urllib.request; print(urllib.request.urlopen('http://127.0.0.1:8080/metrics').read().decode())")
        assert re.search(r"^llamacpp:tokens_predicted_total [1-9]", metrics, re.M)
    first = min(r["Start"] for r in samples.values())
    return [dict(slot=slot, start_ns=r["Start"] - first, FirstReply=r["FirstReply"], Accepted=r["Accepted"])
            for slot, r in samples.items()]


if __name__ == "__main__":
    output = Path(sys.argv[1])
    with ExitStack() as stack:
        samples = wave(stack)
    with output.open("x") as report:
        print(json.dumps(samples, indent=2), file=report)
