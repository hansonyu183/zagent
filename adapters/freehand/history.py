"""Read completed text turns from an isolated, quiescent Freehand 0.1.5 session."""

import hashlib
import json

from freehand import export, session


def read_delta(sid, cursor, *, allow_text):
    """Recheck the entire visible prefix before returning only newly approved turns."""
    folder = session.find(sid)
    if folder is None or folder.name != sid:
        raise ValueError("full session ID required")
    info = session.info(folder)
    if info["id"] != sid or info["meta"]["status"] not in ("done", "idle"):
        raise ValueError("incomplete session")

    # Headless -p stores its first instruction outside the journal. Titles are truncated.
    task = folder / "task.md"
    if not task.is_file():
        raise ValueError("missing initial instruction")
    first = export.user_text(task.read_text(encoding="utf-8"))
    events = [{"kind": "user", "text": first}, *export.timeline(folder)]
    count = info["turns"]
    if type(count) is not int or count <= 0 or len(events) != 3 * count:
        raise ValueError("incomplete or unsupported history")
    rows = []
    for index in range(count):
        user, step, answer = events[3 * index : 3 * index + 3]
        if (
            (user["kind"], step["kind"], answer["kind"]) != ("user", "step", "assistant")
            or user.get("images")
            or user.get("queued")
            or answer["partial"]
            or any(type(step[k]) is not int or step[k] < 0 for k in ("input_tokens", "output_tokens"))
        ):
            raise ValueError("expected plain text turns")
        if not allow_text(user["text"]) or not allow_text(answer["text"]):
            raise ValueError("unapproved history")
        rows.append(
            {
                "turn": index + 1,
                "user": user["text"],
                "assistant": answer["text"],
                "input_tokens": step["input_tokens"],
                "output_tokens": step["output_tokens"],
            }
        )

    def checkpoint(n):
        raw = json.dumps([sid, rows[:n]], sort_keys=True).encode()
        return [n, hashlib.sha256(raw).hexdigest()]

    start = 0
    if cursor is not None:
        start = cursor[0]
        if not 0 < start <= count or checkpoint(start) != cursor:
            raise ValueError("history diverged")
    return rows[start:], checkpoint(count)


def collect(request):
    """Only release a complete, ordered prefix admitted by the private host."""
    approved = iter(digest for pair in request["approved"] for digest in pair)

    def allowed(text):
        return hashlib.sha256(text.encode()).hexdigest() == next(approved, None)

    rows, (_, digest) = read_delta(request["history"], request["cursor"], allow_text=allowed)
    if next(approved, None) is not None:
        raise ValueError("incomplete history")
    print(json.dumps({"rows": rows, "digest": digest}))
