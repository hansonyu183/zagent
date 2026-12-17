"""Use #89's signed input, collection, scoped lookup and source withdrawal.
Replace its retrieval matrix only in the disposable receiver test build.
"""
import json
import os
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.ab import exercise, fixture, source
from tests.freehand.acceptance import docker


def overlay(root):
    original = Path("tests/freehand/testdata/history_ab_test.go").resolve()
    code = original.read_text().split('b, err := search("green")')[0]
    code = code.replace('"slices"', '''"crypto/ed25519"; "encoding/json"; "errors"; "path/filepath"; "time"; "strings"
        "github.com/hansonyu183/zagent/internal/collaboration"
        "github.com/hansonyu183/zagent/internal/governance"
        "github.com/hansonyu183/zagent/internal/scheduler"''')
    # Check the exact locator before CopyAB, even for a unique keyword hit.
    code = code.replace("search := func(term string)", "search := func(term string, approved freehand.Message)")
    code = code.replace("return r.Inbox.CopyAB", """if ref.ID != approved.MessageID || ref.Conversation != approved.ConversationID {
        return freehand.HistoryCopy{}, governance.Forbidden
    }
    return r.Inbox.CopyAB""")
    signer = Path("internal/collaboration/signer_test.go").read_text()
    signer = signer[signer.index("func signer("):].replace('filepath.Join(dir, "signer")', 'os.Getenv("ZA51_SIGNER")')
    probe = root / "history_test.go"
    probe.write_text(code + Path("tests/management/testdata/history.go.inc").read_text() + signer)
    config = root / "history.json"
    config.write_text(json.dumps({"Replace": {str(original): str(probe)}}))
    os.environ["GOFLAGS"] = f"-tags=collaboration -overlay={config}"


with ExitStack() as stack:
    root, env, box = fixture(stack)
    env.update(ZA44_HISTORY="1", ZA44_ROOT=str(Path.cwd()), ZA40_INBOX_BOX=box)
    overlay(root)
    exercise(source(), root, env)
    inputs = docker("exec", box, "cat", "/tmp/inputs").splitlines()
    assert len(inputs) == 4 and "violet-followup" in inputs[-1]
    assert not any(mark in inputs[-1] for mark in ("green-original", "violet-original", "AB-1", "AB-2"))
    print("Only approved follow-up consumed. One scoped reply. Revoked source and decision withheld.")
