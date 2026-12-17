"""Run the trusted disclosure history reader against the isolated OIT reference service."""
import os
import subprocess
from contextlib import ExitStack

from tests.freehand.ab import reference
from tests.freehand.inbox import private_database

with ExitStack() as stack:
    root, env = private_database(stack, None)
    src = root / "oit-go"
    pin = "c2c0a1db25fe802e7c41b6ccffd7c1d7ab25405c"
    subprocess.run(["git", "clone", "-q", "--shared", "--no-checkout", os.environ["OIT_SRC"], src], check=True)
    subprocess.run(["git", "checkout", "-q", "--detach", pin], cwd=src, check=True)
    subprocess.run(["createdb", "inbox"], env=env, check=True)
    subprocess.run(["go", "test", "-race", "-c", "-o", root / "receive",
                    "tests/rpc/testdata/source_test.go"], check=True)
    reference(src, root, env)
