"""Request the current directory over the private Hub socket."""

import json
import socket
from pathlib import Path

from fastapi import HTTPException


def accounts(path: Path, system: str):
    try:
        with socket.socket(socket.AF_UNIX) as conn:
            conn.settimeout(25)
            conn.connect(str(path))
            conn.sendall(system.encode() + b"\n")
            with conn.makefile("rb") as stream:
                return json.loads(stream.readline())
    except (OSError, ValueError):
        raise HTTPException(503, "账号目录不可用，请稍后重试") from None
