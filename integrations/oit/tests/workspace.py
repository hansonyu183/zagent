"""Build against the selected read-only OIT checkout in a temporary Go workspace."""
import json
import os
from pathlib import Path
import subprocess
import sys

dest, src = (Path(arg).resolve() for arg in sys.argv[1:3])
module = Path(__file__).resolve().parents[1]
subprocess.run(
    ["go", "work", "init", module.parents[1], module, src],
    cwd=dest, env=dict(os.environ, GOWORK="off"), check=True,
)
# Only white-box tests use OIT's private synthetic fixtures.
if sys.argv[3:]:
    fixtures = module / "tests/firstsend/testdata"
    files = [path for arg in sys.argv[3:] for path in
             (fixtures.glob("*_test.go") if arg == "channel" else [Path(arg).resolve()])]
    if "channel" not in sys.argv[3:]:
        files.append(fixtures / "authority_test.go")
    overlay = {str(src / "cmd/oit/httpapi" / ("za_" + p.stem + "_test.go")): str(p) for p in files}
    (dest / "overlay.json").write_text(json.dumps({"Replace": overlay}))
