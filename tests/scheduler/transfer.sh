#!/usr/bin/env bash
# Compose the selected handover with the real #125 acceptance, in a disposable tree.
set -euo pipefail
source "$(dirname "$0")/../recovery/integration.bash" c9fd64b6f59970d4d19e091287b78af6d5fc224b 7c31386c0200c1d895a436dac12e310b9c5b155e
cp tests/recovery/testdata/task.go internal/scheduler/task.go
python3 - <<'PY'
from pathlib import Path

test = Path("internal/management/transfer_test.go")
src = test.read_text()
src = src.replace("refs := []collaboration.BatchRef", "_, err = db.Exec(ctx, scheduler.TaskSchema)\n check(err)\n refs := []collaboration.BatchRef")
src = src.replace('t.Log("same owner and attempt, only newest acceptance admitted and locked")',
                  Path("tests/scheduler/testdata/transfer.go.inc").read_text())
test.write_text(src)
script = Path("tests/management/collaboration.sh")
script.write_text(script.read_text()
    .replace("ZA39_PORT=39557", 'ZA39_PORT="$ZA52_PORT"')
    .replace("go test -race", "go test -tags collaboration,transfer -race")
    .replace("SELECT r.requester", """SELECT b.agent,executor,b.plan,b.occurrence,attempt,state,execution_transfer=t.transfer_id AS latest
FROM scheduler_batches b JOIN collaboration_tasks t ON b.collaboration_id=t.id
WHERE b.executor IS NOT NULL;
SELECT r.requester"""))
PY
ZA57_MODE=selected bash tests/management/collaboration.sh | tee "$tmp/result"
grep -q 'transferred batch completed once' "$tmp/result"
