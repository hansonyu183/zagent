#!/usr/bin/env bash
# Only the selected-transfer checkpoint. No production routes or shared services.
set -euo pipefail
pin=f0be2ce0de19797f5d59e1f02ebdd3dbdda62008
mode=selected
if [[ ${1:-} == execution ]]; then
  pin=c9fd64b6f59970d4d19e091287b78af6d5fc224b
  mode=execution
fi
source "$(dirname "$0")/integration.bash" "$pin" 7c31386c0200c1d895a436dac12e310b9c5b155e
cp tests/recovery/testdata/task.go internal/scheduler/task.go
# Expose the real offline primitives only inside the disposable build.
cat >internal/recovery/transfer_fixture.go <<'GO'
package recovery
var CapturePlatform = (*Service).dump
var RestorePlatform = restoreDatabase
GO
python3 - "$mode" <<'PY'
from pathlib import Path
import sys

# Reuse #125's protected admin login, online recipient and original session.
src = Path("internal/management/transfer_test.go").read_text()
setup = src[src.index("ctx := context.Background()"):src.index("refs :=")]
test = Path("tests/recovery/testdata/transfer.go").read_text()
tags = "collaboration"
if sys.argv[1] == "execution":
    tags += ",transfer"
    test = test.replace("// EXECUTION HISTORY", Path("tests/recovery/testdata/execution.go.inc").read_text())
Path("internal/management/history_test.go").write_text(test.replace("// LOGIN FIXTURE", setup))
script = Path("tests/management/collaboration.sh")
Path("tests/management/history.sh").write_text(script.read_text()
    .replace("ZA39_PORT=39557", 'ZA39_PORT="$ZA52_PORT"')
    .replace("^TestTaskTransfer$", "^TestTransferHistory$")
    .replace("go test -race", f"go test -tags {tags} -race"))
PY
ZA57_MODE="$mode" bash tests/management/history.sh | tee "$tmp/result"
grep -q '^--- PASS: TestTransferHistory ' "$tmp/result"
