"""Real RPC peers with isolated governance and text-only loopback responses."""

import json
import subprocess
from contextlib import ExitStack

from tests.freehand.acceptance import docker, turn, upload
from tests.freehand.configuration import (
    assert_instructions,
    configuration_fixture,
    offline_sandbox,
)
from tests.freehand.linked import AGENTS
from tests.rpc.acceptance import RUN, shell_fixture


def verify(stack, govern, profile, framework):
    agent = profile["id"]
    name = offline_sandbox(stack, "za49:cfg-" + framework)
    department = "department:" + profile["department"]
    snapshot = {
        "enterprise": govern("instruction", scope="enterprise")["content"],
        "agent": govern("instruction", scope="agent:" + agent)["content"],
        "gateway": "http://127.0.0.1:8080/v1",
        "shell": govern("check", agent=agent, resource="operation:shell:call")["decision"],
    }

    assert snapshot["enterprise"] == "公司指令" and snapshot["agent"] == "个人指令-" + agent
    run = ["python", "/tmp/capture.py", *RUN]

    def select(model):
        govern("model", agent=agent, model=model, key="local", rate=2)
        (row,) = [row for row in govern("models") if row["agent"] == agent]
        assert row["model"] == model
        snapshot["model"] = row["model"]

    def revise_department(content):
        current = govern("instruction", scope=department)
        govern("instructions", scope=department, content=content, expectedVersion=current["version"])
        updated = govern("instruction", scope=department)
        assert updated["content"] == content
        snapshot["department"] = updated["content"]

    def publish():
        upload(name, "/etc/zagent-runtime.json", json.dumps(snapshot))

    def rejected(**params):
        turn(name, {"message": "拒绝探测", **params}, 1, run=run)
        docker("exec", name, "test", "!", "-e", "/tmp/request")

    def check(previous=None):
        publish()
        if previous:
            rejected(session=previous)
        result = turn(name, {"message": "本轮探测"}, run=run)
        body = json.loads(docker("exec", name, "cat", "/tmp/request"))
        assert body["model"] == snapshot["model"]
        if framework == "codex":
            prompt = "\n".join(
                part["text"] for m in body["input"] if m.get("role") == "developer" for part in m["content"]
            )
        else:
            prompt = "\n".join(m["content"] for m in body["messages"] if m["role"] == "system")
            assert [tool["function"]["name"] for tool in body["tools"]] == ["bash"]
        assert_instructions(snapshot, prompt)
        return result["session"]

    revise_department("部门指令-" + profile["department"])
    select("gpt-5.4")
    # The host validates a trusted HTTPS target. No inference during installation.
    gateway = "https://gateway.invalid/v1"
    validate = ["python3", "-I", "adapters/rpc/runtime.py", "--validate", snapshot["model"], gateway]
    raw = json.dumps(dict(snapshot, gateway=gateway))
    checked = json.loads(subprocess.check_output(validate, text=True, input=raw))
    assert checked == dict(type="configuration", valid=True, loaded=False, digest=checked["digest"])
    for invalid in (dict(snapshot, gateway=gateway, shell="deny"), snapshot):
        refused = subprocess.run(validate, text=True, input=json.dumps(invalid), capture_output=True)
        assert refused.returncode == 1 and json.loads(refused.stdout)["valid"] is False
    upload(name, "/etc/zagent-runtime.json", raw)
    loaded = json.loads(docker("exec", name, *RUN, "--load"))
    assert loaded == dict(
        checked, loaded=True, framework=framework, model=snapshot["model"],
        frameworkVersion={"codex": "0.177.1", "pi": "1.10.0"}[framework],
    )
    assert docker("exec", name, *RUN, "--probe") == checked["digest"]
    assert not docker("exec", name, "find", "/workspace", "-name", "*.jsonl")
    print("native load verified", framework, loaded["frameworkVersion"], profile["kind"], agent, flush=True)

    initial = check()
    resumed = turn(name, {"message": "同配置续接", "session": initial}, run=run)
    assert resumed["session"] == initial
    select("gpt-5.2")
    changed = check(initial)
    revise_department("部门指令-新版-" + profile["department"])
    check(changed)
    snapshot["native"] = {"max_output_tokens": 1}
    publish()
    rejected()
    print("model and instruction boundaries verified", flush=True)


if __name__ == "__main__":
    with ExitStack() as stack:
        govern, profiles = configuration_fixture(stack)
        shell_fixture(govern, AGENTS)
        govern("instructions", scope="enterprise", content="公司指令", expectedVersion=0)
        for agent in AGENTS:
            govern("instructions", scope="agent:" + agent, content="个人指令-" + agent, expectedVersion=0)
        for framework in ("codex", "pi"):
            for agent in AGENTS:
                with ExitStack() as sandbox:
                    verify(sandbox, govern, profiles[agent], framework)
