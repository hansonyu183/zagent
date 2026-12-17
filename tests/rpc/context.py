"""Run via context.sh. Only the trusted host sees both offline targets."""
import json
import os
from contextlib import ExitStack
from pathlib import Path

from tests.freehand import configuration
from tests.freehand.ab import exercise, fixture, source
from tests.freehand.acceptance import docker
from tests.rpc.inbox import configure


def overlay(root):
    original = Path("tests/freehand/testdata/history_ab_test.go").resolve()
    code = original.read_text().split("_, err = r.Inbox.SummarizeAB(ctx, mixed)")[0]
    code = code.replace("import (", '''import (
        "encoding/json"
        "github.com/hansonyu183/zagent/adapters/rpc"
        "github.com/hansonyu183/zagent/internal/governance"''')
    probe = root / "context_test.go"
    probe.write_text(code + Path("tests/rpc/testdata/context_turns.go.inc").read_text())
    config = root / "context.json"
    config.write_text(json.dumps({"Replace": {str(original): str(probe)}}))
    os.environ["GOFLAGS"] = f"-overlay={config}"


def inputs(box):
    return [json.loads(line)["messages"] for line in docker("exec", box, "cat", "/tmp/inputs").splitlines()]


def verify(stack):
    # Use #89's private capture with distinct receipts for each fresh turn.
    configuration.CAPTURE = configuration.CAPTURE.replace('if b"history-next" in data:', '''if b"pi-progress" in data:
                reply = "freehand-updated"
            elif b"mixed-purple" in data:
                reply = "baseline"
            elif b"green-note" in data:
                reply = "pi-progress"
            elif b"green-original" in data and b"violet-followup" not in data:
                reply = "green-note"
            elif b"history-next" in data:''').replace('if sys.argv[1] in ("--tool", "--inbox"):',
                                                        'if len(sys.argv) == 2:')
    root, env, box = fixture(stack)
    pi = configuration.offline_sandbox(stack, "za56:pi", agent="buyer", cold_command=("python", "/tmp/capture.py", "--history"))
    configure(pi, "probe")
    docker("start", pi)
    for cid in (box, pi):
        assert docker("inspect", "-f", "{{.HostConfig.NetworkMode}}", cid) == "none"
    env.update(ZA44_HISTORY="1", ZA44_ROOT=str(Path.cwd()), ZA40_INBOX_BOX=box, ZA49_TARGET=pi)
    overlay(root)
    exercise(source(), root, env)
    original = inputs(box)
    assert len(original) == 7
    baseline = json.dumps(original[-2])
    assert all(mark in baseline for mark in ("AB-1", "AB-2", "history-next", "violet-original", "violet-followup", "green-original", "mixed-purple", "green-note"))
    (target,) = inputs(pi)
    for messages, summary in [(target, "green-note"), (original[-1], "pi-progress")]:
        raw = json.dumps(messages, ensure_ascii=False)
        assert not any(mark in raw for mark in ("AB-1", "violet", "history-next", "mixed-purple"))
        turns = [m for m in messages if m["role"] != "system"]
        assert len(turns) == 1 and turns[0]["role"] == "user"
        text = turns[0]["content"]
        if isinstance(text, list):
            (block,) = text
            text = block["text"]
        payload = json.loads(text.split("仅归纳以下历史回复：", 1)[1])
        note, recent = payload
        assert note == "summary: " + summary
        assert json.loads(recent) == {
            "assistant": "green-original", "user": "请归纳此单",
            "document": {"ledger": "west", "type": "AB", "number": "AB-2"},
        }
    print("Freehand -> Pi -> Freehand: AB-2 pair retained, mixed summary withheld, Pi progress received")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
