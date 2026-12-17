#!/usr/bin/env bash
# Exercise the original collaboration approval against main's online read tool.
set -euo pipefail
cd "$(dirname "$0")/../.."
export ZA52_PORT=39568
base=998f1e92a732a989455e34cdf01ebbb4a8d12c3d
repo=$PWD
setup=$(git show "$base:tests/recovery/integration.bash")
source /dev/stdin "$base" ea08acba9e6d05593c5d36a7763633fa7bd57b17 <<<"$setup"
git -C "$repo" show 3c0ff5d4e804cfce4d8ed3ea3c742b25e6feb133:internal/collaboration/request_test.go > "$tmp/setup.go"
# Reuse the real queue, directory and session setup with a synthetic two-user roster.
python3 - "$tmp/setup.go" <<'PYTHON'
import sys
from pathlib import Path
src = Path(sys.argv[1]).read_text()
setup = src[src.index("name := os.Getenv"):src.index("scope := collaboration.Scope")]
roster = setup[setup.index("for _, a := range"):setup.index("check(commit(func(tx pgx.Tx) error { _, e := directory.Create")]
setup = setup.replace(roster, """for _, a := range []governance.Agent{
    {ID:"procurement",Kind:oit.User,Department:"buy",Ledger:"trial",Operator:"manager"},
    {ID:"finance",Kind:oit.User,Department:"finance",Ledger:"trial",Operator:"worker"},
} {
""").replace('"bob", "audit", "alice"', '"finance", "procurement"')
body = Path("tests/management/testdata/balance.go.inc").read_text()
Path("internal/collaboration/balance_test.go").write_text(body.replace("// SETUP", setup))
# Run the published payables environment with the #263 trial ledger name.
runner = Path("tests/oit/identity.sh").read_text()
runner = runner.replace("ZA39_PORT=39497", "ZA39_PORT=$ZA52_PORT").replace('"id":"east"', '"id":"trial"')
runner = runner.replace("'^TestOnlinePayables$' ./internal/oit", "'^TestBalance$' ./internal/collaboration")
runner = runner.replace('ZA39_DATABASE="$db" ZA39_BIN=', """
ZA39_BIN=$tmp src=$OIT_SRC pin=225a0a465a8a6fc81c84e1dda63d3ac1e238560a
source tests/management/signer.bash
""" + 'ZA39_DATABASE="$db" ZA39_BIN=')
Path("tests/management/run_balance.sh").write_text(runner)
PYTHON
bash tests/management/run_balance.sh payables | tee "$tmp/result"
grep -q '^--- PASS: TestBalance ' "$tmp/result"
