#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/za49.XXXXXXXX")
trap 'rm -r "$tmp"' EXIT
tree=$(git merge-tree --write-tree HEAD a821c9f838948c6d7d9b89710898f28b36dcbd5a)
mkdir "$tmp/src"
git archive "$tree" | tar xf - -C "$tmp/src"
git archive b6e73f79722e516bb2e182bd456d73d23a3c96bb tests/oit/testdata/settlement{,_test}.go | tar xf - -C "$tmp/src"
# D pins the ledger and signer, then composes B's probe with its approval gate.
sed -n '/^git clone /,/^PY$/p' "$tmp/src/tests/management/allocation.sh" >"$tmp/setup"
source "$tmp/setup"
python3 - <<'PY'
from pathlib import Path
# Use the acceptance client's independent login and raw GET, outside the tool.
with Path("tests/oit/fixture.go").open("a") as f:
    f.write('''
func CheckAllocationPage(t *testing.T, out any) {
    LoginAs(t, "east", "worker").call("ebm/ebm_rep.pay/C/flows?partyId=S1&brandId=B1&from=20260101&through=20260103&limit=100", &bytes.Buffer{}, out)
}
''')
src = Path("tests/oit/testdata/settlement_test.go").read_text()
src = src[:src.index('first := ask(')].replace('dbname=east', 'dbname=postgres_east')
# Keep #138's RPC sandbox prerequisite alongside D's department schedule policy.
src = src.replace('"tool:scheduler": "allow"', '"tool:scheduler": "allow", "tool:shell": "allow"')
src = src.replace('import (', '''import (
    "github.com/hansonyu183/zagent/adapters/freehand"
    "github.com/hansonyu183/zagent/internal/freehandhost"''')
src = src.replace('key, sign := signer(t)', 'checkpoint(t, "bound")\n key, sign := signer(t)')
src = src.replace('run := func(i collaboration.Intent', '''var runs freehandhost.TaskRuns
    run := func(k freehandhost.TaskAttempt, i collaboration.Intent''')
src = src.replace('queries++', '''number, err := runs.Run(ctx, db, k, i.Shown.Scope.Data+"，仅返回原账单编号。")
        must(err)
        if number != fmt.Sprint(q.BillID) {
            t.Fatal("finance selected another bill")
        }
        if err := commit(admit); err != nil {
            return err
        }
        queries++''')
rpc = Path("tests/rpc/testdata/collaboration.go").read_text()
checkpoint = rpc[rpc.index("func checkpoint("):rpc.index("type trial struct")]
body = Path("tests/rpc/testdata/allocation.go.inc").read_text()
Path("cmd/oit-tools/settlement_test.go").write_text(src + body + checkpoint +
    'func TestMain(m *testing.M) { oittest.Run(m) }\n')
PY
# Only the disposable test build can see B's unregistered candidate.
export GOFLAGS="-overlay=$tmp/allocation.json"
echo '{"Replace":{"internal/oit/settlement.go":"tests/oit/testdata/settlement.go"}}' >"$tmp/allocation.json"
go vet -tags collaboration ./cmd/oit-tools
python3 -B -m tests.rpc.balance allocation
