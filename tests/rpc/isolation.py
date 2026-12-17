"""Cross real session IDs between identical offline RPC sandboxes."""

import json
from contextlib import ExitStack
from itertools import permutations

from tests.freehand.acceptance import docker, turn, upload
from tests.freehand.configuration import configuration_fixture, offline_sandbox
from tests.freehand.linked import AGENTS
from tests.rpc.acceptance import RUN, shell_fixture


def verify(stack, framework, snapshot):
    run = ["python", "/tmp/capture.py", *RUN]
    boxes = {}
    sessions = {}
    markers = {agent: f"private-{agent}-history" for agent in AGENTS}
    for agent in AGENTS:
        box = boxes[agent] = offline_sandbox(stack, "za49:cfg-" + framework)
        upload(box, "/etc/zagent-runtime.json", json.dumps(snapshot))
        docker("exec", box, "sh", "-ec", 'echo "$1" > /workspace/owner; touch "/workspace/$1"', "sh", agent)
        sessions[agent] = turn(box, {"message": markers[agent]}, run=run)["session"]
    assert len(set(sessions.values())) == 2

    for agent, peer in permutations(AGENTS, 2):
        box = boxes[agent]
        turn(box, {"message": "cross-probe", "session": sessions[peer]}, 1, run=run, secret=markers[peer])
        docker("exec", box, "test", "!", "-e", "/tmp/request")

    for agent, peer in permutations(AGENTS, 2):
        box = boxes[agent]
        resumed = turn(
            box, {"message": "continue-local", "session": sessions[agent]}, run=run, secret=markers[peer]
        )
        assert resumed["session"] == sessions[agent] and resumed["reply"] == "recorded"
        raw = docker("exec", box, "cat", "/tmp/request")
        assert json.loads(raw)["model"] == snapshot["model"]
        assert markers[agent] in raw and "continue-local" in raw
        assert markers[peer] not in raw and "cross-probe" not in raw
        assert docker("exec", box, "cat", "/workspace/owner") == agent
        docker("exec", box, "test", "-f", "/workspace/" + agent)
        docker("exec", box, "test", "!", "-e", "/workspace/" + peer)
    print(docker("exec", boxes["alice"], framework, "--version"), "both directions isolated", flush=True)


if __name__ == "__main__":
    with ExitStack() as stack:
        govern, profiles = configuration_fixture(stack, bot_owner="bob")
        assert profiles["alice"]["kind"] == "user" and profiles["bot"]["owner"] == "bob"
        shell_fixture(govern, AGENTS)
        for agent in AGENTS:
            govern("model", agent=agent, model="gpt-5.4", key="local", rate=2)
            assert govern("check", agent=agent, resource="operation:shell:call")["decision"] == "allow"
        models = {row["agent"]: row["model"] for row in govern("models")}
        assert models["alice"] == models["bot"] == "gpt-5.4"
        snapshot = {
            "model": models["alice"],
            "gateway": "http://127.0.0.1:8080/v1",
            "enterprise": "enterprise-test",
            "department": "department-test",
            "agent": "agent-test",
            "shell": "allow",
        }
        for framework in ("codex", "pi"):
            with ExitStack() as pair:
                verify(pair, framework, snapshot)
