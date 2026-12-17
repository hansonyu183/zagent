#!/usr/bin/env bash
# Join the two pinned host tests in a disposable tree. No sandbox protocol changes.
set -euo pipefail
cd "$(dirname "$0")/../.."
umask 077
engine="unix://${ZA43_SOCKET:?dedicated Freehand engine required}"
containers=$(docker -H "$engine" ps -aq)
[[ -z $containers ]] || { echo 'expected an empty engine' >&2; exit 1; }
tmp=$(mktemp -d "${TMPDIR:-/tmp}/d46.XXXXXXXX")
trap 'rm -r "$tmp"' EXIT
b=88b13d792ce5ccae95c64c36bc860ea6e68f25b0
mkdir "$tmp/src"
git archive "$b" | tar -xf - -C "$tmp/src"
git archive HEAD cmd/zagent/main.go internal/management tests/management/{employee.sh,testdata/employee.go} tests/oit/{fixture.go,abprobe} | tar -xf - -C "$tmp/src"
git clone -q --shared --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach 7c31386c0200c1d895a436dac12e310b9c5b155e
cd -P "$tmp/src"
cp tests/oit/testdata/employee_test.go internal/management/ab_delivery_test.go

python3 - <<'PY'
import json
from pathlib import Path

test = Path("internal/oit/execution_test.go").resolve()
employee = test.read_text()
host = test.with_name("handoff_test.go").read_text()
# Keep the actual socketpair, child launch, model call and private key capture.
launch = host[host.index("fd, err :="):host.index("var prior string")]
turn = host[host.index("run := exec.CommandContext"):host.index("idBefore :=")]
# Keep the original employee evidence, signature, SQL checks and replay refusal.
decision = employee[employee.index("decide :="):employee.index("var got toolReply")]
replay = employee[employee.index('verify("consumed")'):employee.index('\n}', employee.index('verify("consumed")'))]
code = employee[:employee.index('ctx := context.Background()', employee.index('func TestABEmployeeDelivery'))]
code = code.replace('import (', 'import ("bytes"; "net"; "syscall"; "time"')
code += '''
    id := os.Getenv("ZA43_FREEHAND")
    db := toolDB(t)
    f := newABFixture(t, db)
''' + launch + '''
    var prior, pending string
    for _, mode := range []string{"first", "online"} {
''' + turn + r'''
    key, id := event.Key, f.waiting(event.Key)
    deliver := func() {
        must(t, send.Encode(map[string]string{"action":"deliver", "key":key}))
        must(t, run.Wait())
    }
    if mode == "first" {
        deliver()
        if strings.TrimSpace(result.String()) != `{"code":503,"data":{"state":"unavailable"}}` || f.waiting(key) != id {
            t.Fatal("unsigned call disclosed data or changed wait")
        }
        prior, pending = key, id
        continue
    }
''' + decision + '''
    deliver()
    want, err := json.Marshal(map[string]any{"code":200, "data":toolReply{State:"ok", Rows:[]Receipt{f.baseline}}})
    must(t, err)
    if !bytes.Equal(bytes.TrimSpace(result.Bytes()), want) || f.waiting(prior) != pending {
        t.Fatal("unexpected original reply or wrong wait consumed")
    }
''' + replay + '\n}\n' + employee[employee.index('\n}\n\nfunc TestABWaitRestart'):]
overlay = Path("../employee_test.go").resolve()
overlay.write_text(code)
Path("../overlay.json").write_text(json.dumps({"Replace": {str(test): str(overlay)}}))
PY
GOFLAGS="-overlay=$tmp/overlay.json" tests/management/employee.sh tests/oit/identity.sh employee-ab freehand
