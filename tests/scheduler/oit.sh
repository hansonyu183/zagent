# Sourced by the dedicated OIT replays. Only the temporary archive is patched.
: "${ZAGENT_SOCKET:?dedicated empty Docker engine required}"
: "${ZAGENT_IMAGE:?preloaded Alpine fixture required}"
[[ -S $ZAGENT_SOCKET ]]
umask 077
tmp=$(mktemp -d "${ZA55_TMP:-/tmp}/za55.XXXXXXXX")
cleanup() {
    if [[ -f $tmp/pg/postmaster.pid ]]; then pg_ctl -D "$tmp/pg" -m fast -w stop; fi
    rm -r "$tmp"
}
trap cleanup EXIT
export TMPDIR=$tmp
mkdir "$tmp/src"
git archive "$tree" | tar -xf - -C "$tmp/src"
git clone -q --shared --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach "$revision"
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
cd -P "$tmp/src"
if [[ $scenario == collaboration ]]; then return; fi
python3 - "$scenario" <<'PY'
import sys
from pathlib import Path

def replace(name, anchor, value):
    path = Path(name)
    src = path.read_text()
    if src.count(anchor) != 1:
        raise SystemExit("unexpected integration fixture: " + name)
    path.write_text(src.replace(anchor, value))

replace("tests/oit/identity.sh", "ZA39_DATABASE=\"$db\" ZA39_BIN=",
        'go build -o "$tmp/zagent-scheduler" ./cmd/zagent-scheduler\nZA39_DATABASE="$db" ZA39_BIN=')
if sys.argv[1] == "confirmation":
    replace("internal/oit/catalog_test.go", "stop := startManagement(t)", "stop := platformRestart(t)")
    replace("internal/oit/execution_test.go", "id := f.waiting(key)",
            "id := f.waiting(key)\n\tcheckABRestart(t, f, key, id)")
    replace("tests/oit/identity.sh", "export ZA39_PORT=39494", 'export ZA39_PORT="$ZA55_PORT"')
else:
    replace("tests/oit/identity.sh", "export ZA39_PORT=39319; suite=(./internal/oit)",
            'export ZA39_PORT="$ZA55_PORT"; suite=(-run "^TestRatedAB$" ./internal/oit)')
PY
