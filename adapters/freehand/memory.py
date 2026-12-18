"""Per-Agent long-term memory inside the sandbox workspace.

The store is plain JSON under the durable workspace so recovery archives it
with the agent's files. The sandbox holds no identity: provenance beyond the
native session id is attached by the trusted host during platform sync, and
seal flags written back by the host hide entries whose source access was
revoked. Credentials are refused at write time and filtered again on sync.
"""

import argparse
import fcntl
import json
import re
import sys
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path("/workspace")
STORE = ROOT / ".freehand" / "memory.json"
LIMIT = 500

REFUSED = "内容疑似包含凭证或密钥，已拒绝。"
MISSING = "没有匹配的记忆。"

# Conservative credential shapes. Rejection is safe: the user sees a refusal
# and can rephrase. Platform sync runs the same patterns a second time.
PATTERNS = [
    re.compile(r"sk-[A-Za-z0-9_-]{12,}"),
    re.compile(r"AKIA[0-9A-Z]{16}"),
    re.compile(r"gh[pousr]_[A-Za-z0-9]{20,}"),
    re.compile(r"xox[baprs]-[A-Za-z0-9-]{10,}"),
    re.compile(r"Bearer\s+[A-Za-z0-9._-]{12,}"),
    re.compile(r"(?i)(?:api[_-]?key|secret|token|password|passwd|private[_-]?key)\s*[:=]\s*\S{6,}"),
    re.compile(r"(?:密钥|凭证|口令|密码)\s*[:：=]\s*\S{4,}"),
    # Same shapes as the Go scanner: no lookarounds, refusal is the safe side.
    re.compile(r"[A-Za-z0-9+/]{40,}={0,2}"),
    re.compile(r"[0-9a-fA-F]{32,}"),
]


def suspicious(content):
    return any(p.search(content) for p in PATTERNS)


def valid_content(content):
    content = content.strip()
    return (
        0 < len(content) <= LIMIT
        and content.isprintable()
        and "\x00" not in content
    )


def now():
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


class Memory:
    def __init__(self, store=STORE):
        self.store = store

    def _load(self):
        if not self.store.exists():
            return {"version": 1, "next": 1, "entries": []}
        data = json.loads(self.store.read_text())
        if data.get("version") != 1 or not isinstance(data.get("entries"), list):
            raise ValueError("memory store version")
        # IDs never repeat, even after deletion: the platform mirror matches
        # entries by id across sync passes.
        data.setdefault(
            "next",
            max((int(row["id"][1:]) for row in data["entries"] if row.get("id", "").startswith("m") and row["id"][1:].isdigit()), default=0) + 1,
        )
        return data

    def _save(self, data):
        self.store.parent.mkdir(parents=True, exist_ok=True)
        tmp = self.store.with_suffix(".json.tmp")
        tmp.write_text(json.dumps(data, ensure_ascii=False, indent=1))
        tmp.replace(self.store)

    def _locked(self, fn):
        self.store.parent.mkdir(parents=True, exist_ok=True)
        with (self.store.parent / "memory.lock").open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            return fn(self._load())

    @staticmethod
    def _next_id(data):
        top = int(data.get("next", 1))
        data["next"] = top + 1
        return f"m{top}"

    def remember(self, content, session=""):
        content = content.strip()
        if not valid_content(content):
            return {"ok": False, "reason": "invalid", "reply": REFUSED}
        if suspicious(content):
            return {"ok": False, "reason": "credential", "reply": REFUSED}

        def add(data):
            entry = {
                "id": self._next_id(data),
                "content": content,
                "session": session or "",
                "sealed": False,
                "revision": 1,
                "created": now(),
                "updated": now(),
            }
            data["entries"].append(entry)
            self._save(data)
            return {"ok": True, "id": entry["id"], "reply": f"已记住（编号 {entry['id']}）。"}

        return self._locked(add)

    def _find(self, data, entry_id):
        for row in data["entries"]:
            if row["id"] == entry_id:
                return row
        return None

    def forget(self, entry_id):
        def drop(data):
            entry = self._find(data, entry_id)
            # Sealed entries are invisible: treat them like absent ones so a
            # revoked source cannot be confirmed, changed or purged by id.
            if entry is None or entry.get("sealed"):
                return {"ok": False, "reason": "missing", "reply": MISSING}
            data["entries"].remove(entry)
            self._save(data)
            return {"ok": True, "id": entry_id, "reply": f"已忘记 {entry_id}。"}

        return self._locked(drop)

    def update(self, entry_id, content, session=""):
        content = content.strip()
        if not valid_content(content):
            return {"ok": False, "reason": "invalid", "reply": REFUSED}
        if suspicious(content):
            return {"ok": False, "reason": "credential", "reply": REFUSED}

        def change(data):
            entry = self._find(data, entry_id)
            if entry is None or entry.get("sealed"):
                return {"ok": False, "reason": "missing", "reply": MISSING}
            history = entry.setdefault("history", [])
            history.append(
                {
                    "revision": int(entry.get("revision", 1)),
                    "content": entry["content"],
                    "at": now(),
                }
            )
            del history[:-20]  # keep important changes bounded
            entry["content"] = content
            entry["revision"] = int(entry.get("revision", 1)) + 1
            entry["session"] = session or entry.get("session", "")
            entry["updated"] = now()
            self._save(data)
            return {"ok": True, "id": entry_id, "reply": f"已修改 {entry_id}。"}

        return self._locked(change)

    def search(self, keyword=""):
        keyword = keyword.strip()

        def query(data):
            rows = [
                row
                for row in data["entries"]
                if not row.get("sealed") and (not keyword or keyword in row["content"])
            ]
            return {
                "ok": True,
                "entries": [
                    {"id": row["id"], "content": row["content"], "revision": row.get("revision", 1)}
                    for row in rows
                ],
                "reply": render(rows),
            }

        return self._locked(query)


def render(rows):
    """One agreed text shape for both the sandbox adapter and the host."""
    if not rows:
        return MISSING
    return "\n".join(f"{row['id']} {row['content']}" for row in rows)


DIRECTIVE = re.compile(r"^(记住|忘记|查记忆|改记忆)(?:\s+|$)")


def parse(message):
    """Split a native memory directive. Only exact prefixes count."""
    match = DIRECTIVE.match(message)
    if not match:
        return None
    op, rest = match.group(1), message[match.end():].strip()
    if op == "记住":
        return ("remember", [rest]) if rest else None
    if op == "忘记":
        return ("forget", [rest]) if re.fullmatch(r"m[0-9]+", rest) else None
    if op == "改记忆":
        parts = rest.split(None, 1)
        if len(parts) == 2 and re.fullmatch(r"m[0-9]+", parts[0]):
            return ("update", parts)
        return None
    return ("search", [rest])  # 查记忆 with an optional keyword


def dispatch(memory, op, args, session=""):
    if op == "remember":
        return memory.remember(args[0], session)
    if op == "forget":
        return memory.forget(args[0])
    if op == "update":
        return memory.update(args[0], args[1], session)
    return memory.search(args[0])


def main(argv):
    parser = argparse.ArgumentParser(prog="freehand-memory")
    parser.add_argument("op", choices=["remember", "forget", "update", "search"])
    parser.add_argument("args", nargs="*")
    parser.add_argument("--session", default="")
    ns = parser.parse_args(argv)
    need = {"remember": 1, "forget": 1, "update": 2, "search": 0}[ns.op]
    if len(ns.args) < need:
        parser.error(f"{ns.op} needs {need} argument(s)")
    result = dispatch(Memory(), ns.op, ns.args, ns.session)
    print(json.dumps(result, ensure_ascii=False), flush=True)
    return 0 if result["ok"] else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
