"""Use the isolated user installation and the signed employee channel."""

import os
import subprocess
import tempfile
from contextlib import ExitStack
from pathlib import Path
from shutil import copyfile

from tests.freehand.linked import sql
from tests.runtime.host import installed
from tests.tools.acceptance import docker


def verify(stack):
    root = Path(stack.enter_context(tempfile.TemporaryDirectory()))
    archive = root / "oit"
    archive.mkdir()
    rev = "ae86e70acf97da85543a6b2330551ca66b51ce40"
    with subprocess.Popen(["git", "-C", os.environ["OIT_SRC"], "archive", rev], stdout=subprocess.PIPE) as p:
        subprocess.run(["tar", "xf", "-", "-C", archive], stdin=p.stdout, check=True)
        assert p.wait() == 0
    package = archive / "cmd/oit/httpapi"
    copyfile("tests/freehand/testdata/employee_test.go", package / "za44_test.go")
    subprocess.run(["go", "work", "init", Path.cwd(), archive], cwd=root, check=True)
    binary = root / "employee"
    subprocess.run(["go", "test", "-race", "-c", "-o", binary, "./oit/cmd/oit/httpapi"], cwd=root, check=True)
    host, _, cid, _ = installed(stack, "alice")
    for name in ("channel", "inbox"):
        subprocess.run(["createdb", name], env=host, check=True)
    sql(dict(host, PGDATABASE="channel"), (archive / "internal/firstsend/schema.sql").read_text())
    subprocess.run([binary, "-test.run=^TestEmployeeMemory$", "-test.v"], env=host, check=True)
    private = dict(host, PGDATABASE="inbox")
    assert sql(private, "SELECT count(*), count(preferences), count(DISTINCT native_session) FROM freehand_messages") == ["4|2|2"]
    for marker, version in (("before", 1), ("after", 2)):
        sid, = sql(private, f"SELECT native_session FROM freehand_messages WHERE native_session IS NOT NULL AND memory_version={version}")
        task = docker("exec", cid, "cat", f"/workspace/.freehand/sessions/{sid}/task.md")
        assert f"cold-marker {marker}" in task and ("格式=表格" in task) == (marker == "before")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
