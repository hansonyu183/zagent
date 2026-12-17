"""Real RPC peers with isolated governance and text-only loopback responses."""

import json
import secrets
from contextlib import ExitStack

from tests.freehand.acceptance import docker, turn, upload
from tests.freehand.configuration import offline_sandbox
from tests.freehand.linked import AGENTS, OIT, bind
from tests.freehand.quota import governance, management
from tests.rpc.acceptance import RUN, shell_fixture


def verify(stack, govern, profile, framework):
    agent = profile["id"]
    name = offline_sandbox(stack, "za49:cfg-" + framework)
    print(docker("exec", name, framework, "--version"), profile["kind"], flush=True)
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
        assert "\n\n".join(snapshot[k] for k in ("enterprise", "department", "agent")) in prompt
        assert prompt.count("部门指令-") == prompt.count("个人指令-") == 1
        return result["session"]

    revise_department("部门指令-" + profile["department"])
    select("gpt-5.4")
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
        root, env = management(stack, OIT_URL=OIT)
        govern = governance(root, env)
        bind(stack, root, env, govern)
        govern("department", agent="alice", department="sales")
        govern("key", id="local", account="test", provider="script", secret=secrets.token_hex(16))
        shell_fixture(govern, AGENTS)
        profiles = {row["id"]: row for row in govern("agents")}
        assert profiles["alice"]["department"] == "sales" and profiles["bot"]["department"] == "company"
        govern("instructions", scope="enterprise", content="公司指令", expectedVersion=0)
        for agent in AGENTS:
            govern("instructions", scope="agent:" + agent, content="个人指令-" + agent, expectedVersion=0)
        for framework in ("codex", "pi"):
            for agent in AGENTS:
                with ExitStack() as sandbox:
                    verify(sandbox, govern, profiles[agent], framework)
