"""Isolated writer. Only the target's configuration volume is writable."""

import fcntl
import json
import os
import select
import sys
from pathlib import Path

path = Path("/run/zagent") / sys.argv[1]


def replace(raw):
    stage = path.with_suffix(".new")
    stage.unlink(missing_ok=True)
    with stage.open("xb") as out:
        out.write(raw)
        os.fchmod(out.fileno(), 0o444)
    stage.replace(path)


# Keep the old inode until the host accepts the actual native load.
with path.with_suffix(".lock").open("w") as lock:
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    raw = sys.stdin.buffer.readline()
    candidate = json.loads(raw)
    previous = path.with_suffix(".previous")
    if previous.exists():
        previous.replace(path)
        previous.unlink(missing_ok=True)
    existed = path.exists()
    changed = not existed or json.loads(path.read_bytes()) != candidate
    if changed:
        if existed:
            previous.hardlink_to(path)
        replace(raw)
    accepted = False
    try:
        print("ready", flush=True)
        accepted = bool(select.select([sys.stdin], [], [], 30)[0]) and sys.stdin.readline() == "commit\n"
    finally:
        if accepted:
            previous.unlink(missing_ok=True)
        elif changed:
            if existed:
                previous.replace(path)
            else:
                path.unlink()
    sys.exit(0 if accepted else 1)
