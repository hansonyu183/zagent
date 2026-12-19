"""Run a synthetic plugin lab or build in a private, disposable directory."""
import os
from pathlib import Path
import plistlib
import shutil
import signal
import subprocess
import sys
import tempfile
import time

MOUNT = Path("/Volumes/ESSD")
UUID = "1F9B74CB-E1CB-45BD-9CB8-1814C0E7DE77"


def storage():
    if sys.platform != "darwin" or os.environ.get("CI") == "true":
        return Path("/tmp").resolve(strict=True)
    info = plistlib.loads(subprocess.check_output(
        ["/usr/sbin/diskutil", "info", "-plist", MOUNT], stderr=subprocess.DEVNULL))
    base = MOUNT / "AgentData"
    if (info.get("VolumeUUID") != UUID or info.get("MountPoint") != str(MOUNT)
            or info.get("Internal") is not False or base.resolve(strict=True) != base
            or base.stat().st_dev != MOUNT.stat().st_dev):
        raise RuntimeError("invalid ESSD")
    return base


def main(mode, *command):
    interrupted = 0

    def cancel(sig, frame):
        nonlocal interrupted
        interrupted = sig

    for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
        signal.signal(sig, cancel)
    os.umask(0o077)
    stage = "storage"
    root = fd = None
    try:
        base = storage()
        root = Path(tempfile.mkdtemp(prefix="za-", dir=base))
        fd = os.open(root, os.O_DIRECTORY | os.O_NOFOLLOW)
        stage = "process"
        env = dict(os.environ, TMPDIR=str(root), TEMP=str(root), TMP=str(root),
                   PLUGIN_LAB=str(root))
        if mode != "build":
            env.update(HOME=str(root), GOTMPDIR=str(root), PYTHONDONTWRITEBYTECODE="1")
        if mode == "nc":
            env["DOCKER_CONFIG"] = os.environ.get("DOCKER_CONFIG", str(Path.home() / ".docker"))
            env["NC_LAB"] = root.name
        try:
            result = execute(command, env, lambda: interrupted)
        finally:
            if mode == "nc":
                stage = "docker"
                ids = subprocess.check_output(
                    ["docker", "ps", "-aq", "--no-trunc", "--filter", "label=zagent.lab=" + root.name],
                    env=env, text=True).split()
                if ids:
                    subprocess.run(["docker", "rm", "-fv", *ids], env=env, check=True,
                                   stdout=subprocess.DEVNULL)
                stage = "process"
        stage = "identity"
        if storage() != base or not os.path.samestat(os.fstat(fd), root.lstat()):
            raise RuntimeError("lab identity changed")
        if (root / ".runtimes").exists():
            raise RuntimeError("runtime shutdown unconfirmed")
        stage = "cleanup"
        shutil.rmtree(root)
        if interrupted:
            result = 128 + interrupted
        print(f"plugin {mode}: exit={result}, cleaned", file=sys.stderr)
        return result
    except (OSError, RuntimeError, subprocess.SubprocessError, plistlib.InvalidFileException):
        name = root.name if root else "none"
        print(f"plugin {mode}: failed at {stage}, cleanup unconfirmed, lab={name}", file=sys.stderr)
        return 1
    finally:
        if fd is not None:
            os.close(fd)


def execute(command, env, cancelled):
    if cancelled():
        return 0
    try:
        child = subprocess.Popen(command, env=env, start_new_session=True)
    except OSError:
        return 127
    while child.poll() is None:
        if cancelled():
            try:
                # Let Python unwind the Hub and stop its independent sessions.
                os.killpg(child.pid, signal.SIGINT)
            except ProcessLookupError:
                pass
            child.wait(timeout=30)
        time.sleep(.05)
    for _ in range(100):
        try:
            os.killpg(child.pid, 0)
        except ProcessLookupError:
            return child.returncode
        time.sleep(.1)
    raise RuntimeError("live lab processes")


if __name__ == "__main__":
    sys.exit(main(*sys.argv[1:]))
