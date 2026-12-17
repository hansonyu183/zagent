#!/usr/bin/env bash
# Dedicated loopback PostgreSQL, OIT_SRC with the pinned commit. Run from a committed tree.
set -euo pipefail
cd "$(dirname "$0")/../.."
repo=$PWD
queue=662bcdf0395ef16d526e69ab1ccd50246905a69b
source tests/recovery/integration.bash 9108f9cf8c841fc6aee8915775e0effb19a6c0ec 7c31386c0200c1d895a436dac12e310b9c5b155e
git -C "$repo" diff 2d9d04f921be16fcb2d53fe3978a407c43f2bcb5 "$queue" -- internal/scheduler | git apply
cp tests/recovery/testdata/task.go internal/scheduler/
# Reuse D's resume driver through acceptance, claim and report refusals.
sed -n '/^import sys$/,/^Path("tests\/management\/run_report.sh")/p' tests/management/report.sh | python3 - resume
python3 - <<'PY'
from pathlib import Path
driver = Path("internal/management/dispatch_test.go")
src = driver.read_text().split("var notices []dispatch.Execution")[0]
src = src[:src.index("finish :=")] + src[src.index("type summary"):]
src = src.replace("import (", 'import (\n "github.com/hansonyu183/zagent/internal/freehandhost"', 1)
driver.write_text(src + Path("tests/oit/testdata/attempt.go.inc").read_text())
PY
go vet -tags collaboration,transfer ./internal/management
for stop in withdrawal binding policy mismatch; do
  ZA57_STOP=$stop bash tests/management/run_report.sh dispatch | tee "$tmp/result"
  grep -q '^--- PASS: TestPersonnelDispatch ' "$tmp/result"
done
