#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
root=$PWD
tmp=$(mktemp -d /tmp/za55channel.XXXXXXXX)
cleanup() {
    if [[ -f $tmp/db/postmaster.pid ]]; then pg_ctl -D "$tmp/db" -m fast -w stop; fi
    rm -r "$tmp"
}
trap cleanup EXIT
export GOPROXY=off
go build -o "$tmp/zagent-presence" ./cmd/zagent-presence
OIT_SRC=$(cd "${OIT_SRC:-$root/../oit-go}" && pwd)
(cd "$OIT_SRC" && go build -o "$tmp/oit" ./cmd/oit)
go test -race -c -o "$tmp/check" ./integrations/oit/tests/firstsend/testdata
cd "$tmp"
unset PGHOSTADDR PGSERVICE PGPORT PGOPTIONS
export PGHOST="$tmp" PGUSER=postgres PGDATABASE=postgres
initdb -U postgres -A trust -D db --no-locale -E UTF8 >/dev/null
pg_ctl -D db -o "-k $tmp -h ''" -l "$tmp/log" -w start
psql -Xq -v ON_ERROR_STOP=1 -f "$root/integrations/oit/firstsend/schema.sql"
createdb east
psql -Xq -v ON_ERROR_STOP=1 -d east -v amount=11.25 -f "$OIT_SRC/tests/agent/ledger.sql"
./check -test.run '^TestEmployeeTiming$' -test.v
test "$(psql -XAt -v ON_ERROR_STOP=1 -c 'SELECT count(*),bool_and(attempted) FROM oit_channel.first_send')" = '1|t'
