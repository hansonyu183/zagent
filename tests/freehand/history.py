"""Owner sandbox only, synthetic approved text, loopback inference and no external archive."""

import json
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.acceptance import RUN, docker, turn, upload
from tests.freehand.configuration import offline_sandbox

MESSAGES = ["请记住偏好。\n示例颜色为蓝色。", "请改为绿色。", "请忘记颜色偏好。"]
CANARY = "synthetic-canary"
CAPTURE = ["python", "/tmp/capture.py", *RUN]

SNAPSHOT = {
    "enterprise": "synthetic-context",
    "department": "",
    "agent": "test",
    "model": "probe",
    "gateway": "http://127.0.0.1:8080/v1",
}

READ = """
import json, runpy, sys
read = runpy.run_path(sys.argv[2])["read_delta"]
sid, cursor, approved = json.loads(sys.argv[1])
try:
    print(json.dumps(read(sid, cursor, allow_text=approved.__contains__)))
except ValueError:
    print("null")
"""


def delta(cid, sid, cursor=None, approved=MESSAGES, *, reader="/tmp/history.py"):
    request = json.dumps([sid, cursor, [*approved, "recorded"]])
    raw = docker("exec", cid, "python", "-I", "-c", READ, request, reader)
    assert CANARY not in raw
    return json.loads(raw)


def sandbox(stack):
    cid = offline_sandbox(stack, "za44:native")
    prepare(cid)
    return cid


def prepare(cid):
    upload(cid, "/tmp/history.py", Path("adapters/freehand/history.py").read_text())
    upload(cid, "/etc/zagent-freehand.json", json.dumps(SNAPSHOT))


def verify(stack):
    cid = sandbox(stack)
    assert docker("exec", cid, "freehand", "--version") == "freehand 0.1.5"
    commands = docker("exec", cid, "python", "-I", "-c", "from freehand import ui; print(*ui.COMMANDS)")
    assert not {"/memory", "/remember", "/forget"}.intersection(commands.split())
    first = turn(cid, {"message": MESSAGES[0]}, run=CAPTURE)
    sid = first["session"]
    folder = ".freehand/sessions/" + sid
    upload(cid, "/workspace/.freehand/auth.json", json.dumps({"token": CANARY}))
    rows, cursor = delta(cid, sid)
    assert len(rows) == 1 and rows[0]["user"] == MESSAGES[0] and rows[0]["assistant"] == first["reply"]
    assert delta(cid, sid, cursor) == [[], cursor]
    assert delta(cid, sid[:8]) is None
    other = sandbox(stack)
    assert delta(other, sid) is None
    turn(other, {"message": "foreign", "session": sid}, 1)

    docker("exec", cid, "sh", "-c", "echo pending > work")
    fork = docker(
        "exec",
        cid,
        "python",
        "-I",
        "-c",
        "import sys; from freehand import session; print(session.fork(session.find(sys.argv[1])).name)",
        sid,
    )
    assert fork != sid and delta(cid, fork) is None
    for file in ("task.md", "revision"):
        docker("exec", cid, "test", "!", "-e", f".freehand/sessions/{fork}/{file}")
    turn(cid, {"message": "branch", "session": fork}, 1)
    docker("restart", cid, "-t", "1")
    assert docker("exec", cid, "cat", "work") == "pending"
    assert delta(cid, sid) == [rows, cursor]
    fresh = turn(cid, {"message": "独立对话"}, run=CAPTURE)["session"]
    assert "蓝色" not in str(json.loads(docker("exec", cid, "cat", "/tmp/request"))["messages"])
    assert delta(cid, fresh, cursor, approved=["独立对话"]) is None
    for message in MESSAGES[1:]:
        result = turn(cid, {"message": message, "session": sid}, run=CAPTURE)
        assert result["session"] == sid
    docker("exec", cid, "sh", "-c", "echo completed > work")

    def hashes():
        files = ("task.md", "transcript.json", "log/journal.jsonl", ".state/meta.json")
        return docker("exec", cid, "sha256sum", "work", *(folder + "/" + f for f in files))

    before = hashes()
    extra, latest = delta(cid, sid, cursor)
    assert [r["user"] for r in extra] == MESSAGES[1:]
    assert delta(cid, sid) == [rows + extra, latest]
    assert delta(cid, sid, latest) == [[], latest]
    for key in ("input_tokens", "output_tokens"):
        assert sum(row[key] for row in rows + extra) == result["usage"][key]
    assert delta(cid, sid, latest, approved=MESSAGES[1:]) is None
    assert delta(cid, sid, [latest[0], cursor[1]]) is None
    assert hashes() == before
    print("restart, native resume, incremental history and unchanged workspace verified")
    exported = docker("exec", cid, "freehand", "sessions", "export", sid)
    assert MESSAGES[-1] in exported and MESSAGES[0] not in exported
    turn(cid, {"message": "token=" + CANARY, "session": sid}, run=CAPTURE)
    after_forget = json.loads(docker("exec", cid, "cat", "/tmp/request"))
    assert all(any(m in item["content"] for item in after_forget["messages"]) for m in MESSAGES)
    assert delta(cid, sid, latest) is None
    assert CANARY in docker("exec", cid, "freehand", "sessions", "export", sid)
    docker("exec", cid, "freehand", "sessions", "rm", sid, "-y")
    branch = docker("exec", cid, "freehand", "sessions", "export", fork)
    assert MESSAGES[0].splitlines()[0] in branch and MESSAGES[1] not in branch and CANARY not in branch
    print("native branch survived removal of original without later messages")
    assert delta(cid, sid, latest) is None
    turn(cid, {"message": "removed", "session": sid}, 1)
    assert docker("exec", cid, "cat", "work") == "completed"
    print("unapproved text rejected and synthetic session removed")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
