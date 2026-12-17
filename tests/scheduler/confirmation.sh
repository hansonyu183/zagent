#!/usr/bin/env bash
# Run from the #90 candidate. Integrate D's draft only in the disposable archive.
set -euo pipefail
cd "$(dirname "$0")/../.."
: "${ZAGENT_SOCKET:?dedicated empty Docker engine required}"
: "${ZAGENT_IMAGE:?preloaded Alpine fixture required}"
[[ -S $ZAGENT_SOCKET ]]
umask 077
tmp=$(mktemp -d /tmp/za55.XXXXXXXX)
cleanup() {
    if [[ -f $tmp/pg/postmaster.pid ]]; then pg_ctl -D "$tmp/pg" -m fast -w stop; fi
    rm -r "$tmp"
}
trap cleanup EXIT
export TMPDIR=$tmp
mkdir "$tmp/src"
tree=$(git merge-tree --write-tree HEAD a930410f9c5bbf574eda5ea94466537cbf270d4a)
git archive "$tree" | tar -xf - -C "$tmp/src"
git clone -q --shared --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach 29df54019e8692fb668f0454d8875a0deccf6f7d
cd -P "$tmp/src"
# As in employee_recovery.sh, preserve the employee decision and one-shot delivery checks.
cp tests/oit/testdata/employee_test.go internal/management/ab_delivery_test.go
cp tests/scheduler/testdata/confirmation.go internal/oit/platform_restart_test.go
python3 - <<'PY'
from pathlib import Path

def replace(name, anchor, value):
    path = Path(name)
    src = path.read_text()
    if src.count(anchor) != 1:
        raise SystemExit("unexpected integration fixture: " + name)
    path.write_text(src.replace(anchor, value))

replace("internal/oit/catalog_test.go", "stop := startManagement(t)", "stop := platformRestart(t)")
replace("internal/oit/execution_test.go", "id := f.waiting(key)",
        "id := f.waiting(key)\n\tcheckABRestart(t, f, key, id)")
replace("tests/oit/identity.sh", "export ZA39_PORT=39494", 'export ZA39_PORT="$ZA55_PORT"')
replace("tests/oit/identity.sh", "ZA39_DATABASE=\"$db\" ZA39_BIN=",
        'go build -o "$tmp/zagent-scheduler" ./cmd/zagent-scheduler\nZA39_DATABASE="$db" ZA39_BIN=')
PY
port() {
    python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'
}
export PGHOST=127.0.0.1 PGUSER=postgres
PGPORT=$(port)
PGPASSWORD=$(python3 -c 'import secrets; print(secrets.token_hex(24))')
export PGPORT PGPASSWORD
printf '%s\n' "$PGPASSWORD" > "$tmp/pw"
initdb -D "$tmp/pg" -U postgres --auth-host=scram-sha-256 --auth-local=trust --pwfile="$tmp/pw" --no-locale -E UTF8 >/dev/null
pg_ctl -D "$tmp/pg" -l "$tmp/log" -o "-k $tmp -h 127.0.0.1 -p $PGPORT" -w start
ZA55_PORT=$(port)
export ZA55_PORT
tests/management/employee.sh tests/oit/identity.sh employee-ab
