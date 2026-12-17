#!/usr/bin/env bash
# Integration only. Use a disposable local PostgreSQL cluster and the pinned #67 tree.
set -euo pipefail
cd "$(dirname "$0")/../.."
[[ ${PGHOST:-} == 127.0.0.1 && -n ${PGPORT:-} && -n ${ZA52_PORT:-} ]]
umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/za52.XXXXXXXX")
trap 'rm -r "$tmp"' EXIT
export TMPDIR=$tmp
tree=$(git merge-tree --write-tree HEAD a25612394440bf631de9cebcdcdf8471ac41049c)
mkdir "$tmp/src"
git archive "$tree" | tar -xf - -C "$tmp/src"
git clone -q --shared --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach 29df54019e8692fb668f0454d8875a0deccf6f7d
cd -P "$tmp/src"
cp tests/oit/testdata/employee_test.go internal/management/ab_delivery_test.go
cp tests/recovery/testdata/consume.go internal/management/old_id_test.go
cp tests/recovery/testdata/history.go internal/recovery/history_test.go
cp tests/recovery/testdata/rollback.go internal/oit/rollback_test.go
python3 - <<'PY'
from pathlib import Path

def replace(name, anchor, value):
    path = Path(name)
    src = path.read_text()
    if src.count(anchor) != 1:
        raise SystemExit("unexpected integration fixture: " + name)
    path.write_text(src.replace(anchor, value))

# Include the actual association in the source governance fixture for Reconcile.
replace("internal/oit/catalog_test.go", "gov_agents(id,department,enabled) VALUES('buyer','test',true)",
        "gov_agents(id,department,enabled,ledger,operator) VALUES('buyer','test',true,'west','worker')")
test = "internal/oit/execution_test.go"
replace(test, "id := f.waiting(key)", "id := f.waiting(key)\n\twaiting := captureAB(t)")
replace(test, 'verify("approved")', 'verify("approved")\n\tapproved := captureAB(t)')
replace(test, 't.Log("one execution', '''f.stop()
    for state, dir := range map[string]string{"waiting":waiting, "approved":approved} {
        t.Run(state, func(t *testing.T){rollbackAB(t,state,dir,key,id)})
        verify("consumed")
    }
    t.Log("one execution''')
replace("tests/oit/identity.sh", "export ZA39_PORT=39494", 'export ZA39_PORT="$ZA52_PORT"')
replace("tests/oit/identity.sh", 'go test -race -c -o "$tmp/decision"',
        'go test -race -c -o "$tmp/history" ./internal/recovery\n  go test -race -c -o "$tmp/decision"')
PY
tests/management/employee.sh tests/oit/identity.sh employee-ab
