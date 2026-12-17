"""External #55 timer. Only for a new, privately rooted za55boot Colima VM."""
import json
import os
from pathlib import Path
import subprocess
import sys
import time

home = Path(os.environ["COLIMA_HOME"]).resolve()
lima = home / "_lima"
if not __debug__:
    sys.exit("replay requires assertions")
assert home.name == "vm" and home.parent.name.startswith("za55boot.")
assert Path(os.environ["LIMA_HOME"]).resolve() == lima
assert Path(os.environ["DOCKER_CONFIG"]).resolve().parent.name.startswith("za55boot.")
assert list(lima.glob("colima-*")) == [lima / "colima-za55boot"]
ssh = ["ssh", "-S", "none", "-o", "BatchMode=yes", "-o", "ConnectTimeout=2",
       "-F", lima / "colima-za55boot/ssh.config", "lima-colima-za55boot"]
guest = "cd ~/za55 && python3 -B tests/scheduler/server.py "
boot = "cat /proc/sys/kernel/random/boot_id"
expected, = sys.argv[1:]
assert subprocess.check_output([*ssh, boot], text=True).strip() == expected
before = subprocess.check_output([*ssh, guest + "before"], text=True)
print(before, flush=True)
assert json.loads(before)["boot"] == expected
start = time.monotonic()
subprocess.run(["colima", "stop", "-p", "za55boot"], check=True, stdout=sys.stderr)
subprocess.run(["colima", "start", "-p", "za55boot", "--activate=false", "--mount", "none",
                "--ssh-config=false", "--port-forwarder", "none"], check=True, stdout=sys.stderr)
result = subprocess.check_output([*ssh, guest + "after"], input=before, text=True)
elapsed = time.monotonic() - start
print(json.dumps(dict(json.loads(result), upper_seconds=round(elapsed, 3))), flush=True)
assert elapsed <= 300
