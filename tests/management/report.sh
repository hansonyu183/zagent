#!/usr/bin/env bash
# Use the published #72 setup and #120 binding trigger in a disposable tree.
set -euo pipefail
export ZA52_PORT=39561
cd "$(dirname "$0")/../.."
base=b8b83c2c0763a280207bed837772ada564bbb328
setup=$(git show "$base:tests/recovery/integration.bash")
source /dev/stdin "$base" 7c31386c0200c1d895a436dac12e310b9c5b155e <<<"$setup"
cp tests/recovery/testdata/task.go internal/scheduler/
python3 - <<'PY'
from pathlib import Path
src = Path("tests/oit/testdata/dispatch.go").read_text()
start = src.index("func TestPersonnelDispatch")
end = src.index('root := attach(')
setup = src[src.index("{", start)+1:end]
test = Path("tests/management/testdata/report.go").read_text()
Path("internal/organization/dispatch_test.go").write_text(test.replace("// PERSONNEL SETUP", setup))
PY
tests/oit/identity.sh dispatch | tee "$tmp/result"
grep -q '^--- PASS: TestPersonnelDispatch ' "$tmp/result"
