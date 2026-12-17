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
mkdir "$tmp/oit"
git -C "${OIT_SRC:-../oit-go}" archive ae86e70acf97da85543a6b2330551ca66b51ce40 | tar -xf - -C "$tmp/oit"
cp tests/scheduler/testdata/channel_test.go "$tmp/oit/cmd/oit/httpapi/za55_test.go"
cd "$tmp"
go work init "$root" ./oit
unset PGHOSTADDR PGSERVICE PGPORT PGOPTIONS
export PGHOST="$tmp" PGUSER=postgres PGDATABASE=postgres
initdb -U postgres -A trust -D db --no-locale -E UTF8 >/dev/null
pg_ctl -D db -o "-k $tmp -h ''" -l "$tmp/log" -w start
psql -Xq -v ON_ERROR_STOP=1 -f oit/internal/firstsend/schema.sql
go test -race -count=1 -run '^TestEmployeeTiming$' -v ./oit/cmd/oit/httpapi
test "$(psql -XAt -v ON_ERROR_STOP=1 -c 'SELECT count(*),bool_and(attempted) FROM oit_channel.first_send')" = '1|t'
