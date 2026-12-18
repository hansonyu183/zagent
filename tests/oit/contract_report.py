"""Run against a trusted oit-go checkout at #242 or later with #235 history."""

import json
import os
import subprocess
import sys
from pathlib import Path


consumer = Path(__file__).resolve().parents[2] / "cmd/oit-tools/contracts.py"
report=json.loads(subprocess.check_output([sys.executable,"-I",consumer,"--report"]))
assert report["revision"]==subprocess.check_output(["git","-C",os.environ["OIT_RELEASE_REPO"],"rev-parse","HEAD"],text=True).strip()
assert report["limit"]==20 and len(report["version"])==64
print(json.dumps(report))
