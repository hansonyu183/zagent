#!/usr/bin/env bash
# Integration only. Use a disposable local PostgreSQL cluster and the pinned #67 tree.
set -euo pipefail
source "$(dirname "$0")/integration.bash" a25612394440bf631de9cebcdcdf8471ac41049c 505ba02552592f23a21960ee8c9caae500086947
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
