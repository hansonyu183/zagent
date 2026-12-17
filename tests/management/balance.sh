#!/usr/bin/env bash
# Exercise the original collaboration approval against main's online read tool.
set -euo pipefail
cd "$(dirname "$0")/../.."
export ZA52_PORT=39568
base=998f1e92a732a989455e34cdf01ebbb4a8d12c3d
setup=$(git show "$base:tests/recovery/integration.bash")
source /dev/stdin "$base" ea08acba9e6d05593c5d36a7763633fa7bd57b17 <<<"$setup"
export OIT_RELEASE_REPO="$OIT_SRC"
# Reuse the real queue, directory and session setup with a synthetic two-user roster.
python3 - <<'PYTHON'
from pathlib import Path
src = Path("internal/collaboration/request_test.go").read_text()
setup = src[src.index("name := os.Getenv"):src.index("scope := collaboration.Scope")]
roster = setup[setup.index("for _, a := range"):setup.index("check(commit(func(tx pgx.Tx) error { _, e := directory.Create")]
setup = setup.replace(roster, """for _, a := range []governance.Agent{
    {ID:"procurement",Kind:oit.User,Department:"buy",Ledger:"trial",Operator:"manager"},
    {ID:"finance",Kind:oit.User,Department:"finance",Ledger:"trial",Operator:"worker"},
} {
""").replace('"bob", "audit", "alice"', '"finance", "procurement"')
body = Path("tests/management/testdata/balance.go.inc").read_text()
Path("internal/collaboration/balance_test.go").write_text(body.replace("// SETUP", setup))
PYTHON
tests/management/collaboration.sh balance | tee "$tmp/result"
grep -q '^--- PASS: TestBalance ' "$tmp/result"
