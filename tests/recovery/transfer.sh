#!/usr/bin/env bash
# Only the selected-transfer checkpoint. No production routes or shared services.
set -euo pipefail
source "$(dirname "$0")/integration.bash" f0be2ce0de19797f5d59e1f02ebdd3dbdda62008 7c31386c0200c1d895a436dac12e310b9c5b155e
cp tests/recovery/testdata/task.go internal/scheduler/task.go
# Expose the real offline primitives only inside the disposable build.
cat >internal/recovery/transfer_fixture.go <<'GO'
package recovery
var CapturePlatform = (*Service).dump
var RestorePlatform = restoreDatabase
GO
python3 - <<'PY'
from pathlib import Path

# Reuse #125's protected admin login, online recipient and original session.
src = Path("internal/management/transfer_test.go").read_text()
setup = src[src.index("ctx := context.Background()"):src.index("refs :=")]
test = Path("tests/recovery/testdata/transfer.go").read_text()
Path("internal/management/history_test.go").write_text(test.replace("// LOGIN FIXTURE", setup))
script = Path("tests/management/collaboration.sh")
Path("tests/management/history.sh").write_text(script.read_text()
    .replace("ZA39_PORT=39557", 'ZA39_PORT="$ZA52_PORT"')
    .replace("^TestTaskTransfer$", "^TestTransferHistory$")
    .replace("go test -race", "go test -tags collaboration -race"))
PY
ZA57_MODE=selected bash tests/management/history.sh | tee "$tmp/result"
grep -q '^--- PASS: TestTransferHistory ' "$tmp/result"
