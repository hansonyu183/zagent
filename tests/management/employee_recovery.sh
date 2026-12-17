#!/usr/bin/env bash
# Join the two manager outages to B's signed, single-request acceptance.
set -euo pipefail
cd "$(dirname "$0")/../.."
umask 077
tmp=$(mktemp -d /tmp/za46.XXXXXXXX)
trap 'rm -r "$tmp"' EXIT
b=b7db8269d303c6f2eff2c89b243bfa552eecf9cd
mkdir "$tmp/src"
# Do not mix newer main-only tool files into the fixed B candidate.
git archive HEAD -- . ':!cmd/oit-tools' ':!internal/oit' | tar -xf - -C "$tmp/src"
git archive "$b" cmd/oit-tools internal/oit tests/oit/{identity.sh,testdata/employee_test.go} | tar -xf - -C "$tmp/src"
git clone -q --shared --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach 29df54019e8692fb668f0454d8875a0deccf6f7d
cd -P "$tmp/src"
cp tests/oit/testdata/employee_test.go internal/management/ab_delivery_test.go

# Keep the upstream test and its evidence, signing and delivery checks intact.
python3 - <<'PY'
import json
from pathlib import Path

test = Path("internal/oit/execution_test.go").resolve()
code = test.read_text()
for anchor, extra in [
    ("id := f.waiting(key)", r"""
    f.stop()
    if f.run("", "-resume", f.binding.Agent, key) != `{"state":"unavailable"}` || f.waiting(key) != id {
        t.Fatal("lost original wait during outage")
    }
    stop := startManagement(t)
    if f.run("", "-resume", f.binding.Agent, key) != `{"state":"confirm"}` ||
        f.run("", "-deliver", f.binding.Agent, key) != `{"state":"unavailable"}` || f.waiting(key) != id {
        t.Fatal("recovery changed the wait or disclosed data before approval")
    }
    t.Log("waiting survived restart; reconciliation did not approve")
"""),
    ('verify("approved")', r"""
    stop()
    if f.run("", "-deliver", f.binding.Agent, key) != `{"state":"unavailable"}` {
        t.Fatal("disclosure while management stopped")
    }
    verify("approved")
    startManagement(t)
    if f.run("", "-resume", f.binding.Agent, key) != `{"state":"confirm"}` {
        t.Fatal("failed to reconcile the approved operation")
    }
    verify("approved")
    t.Log("approval survived second outage; no consumption on resume")
"""),
]:
    if code.count(anchor) != 1:
        raise SystemExit("unexpected AB fixture")
    code = code.replace(anchor, anchor + extra)
overlay = Path("../recovery_test.go").resolve()
overlay.write_text(code)
Path("../overlay.json").write_text(json.dumps({"Replace": {str(test): str(overlay)}}))
PY
GOFLAGS="-overlay=$tmp/overlay.json" tests/management/employee.sh tests/oit/identity.sh employee-ab
