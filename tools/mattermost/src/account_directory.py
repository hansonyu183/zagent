"""Read a short-lived account list mounted by the trusted Hub operator."""

import json
import time
from pathlib import Path

from fastapi import HTTPException


def accounts(path: Path, system: str):
    try:
        data = json.loads(path.read_bytes())
        if 0 <= time.time() - data["updated"] <= 600:
            return data[system]
    except (OSError, ValueError, KeyError, TypeError):
        pass
    raise HTTPException(503, "账号目录不可用或已过期，请稍后刷新")
