#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
unset PGHOSTADDR PGSERVICE PGPORT PGOPTIONS ZAGENT_SOCKET ZAGENT_IMAGE ZAGENT_BACKUP_CONFIG
tmp=$(mktemp -d /tmp/za-core.XXXXXXXX)
export PGHOST="$tmp" PGUSER="$(id -un)" PGDATABASE=postgres
cleanup(){
 if [[ -e "$tmp/db/postmaster.pid" ]]; then pg_ctl -D "$tmp/db" -m fast -w stop || return 1; fi
 rm -r "$tmp"
}
trap cleanup EXIT
initdb -D "$tmp/db" -A trust --no-locale -E UTF8 >/dev/null
pg_ctl -D "$tmp/db" -o "-k $tmp -h ''" -l "$tmp/log" -w start
for db in za_standalone za46decision za_inbox za_messages za_queue; do createdb "$db"; done
go build -o "$tmp/" ./cmd/zagent ./cmd/zagent-confirm
PGDATABASE=za_standalone ZA_STANDALONE=1 go test -count=1 -race -run '^TestStandalone$' ./internal/management
PGDATABASE=za46decision ZA46_CONFIRM_BIN="$tmp" go test -count=1 -race -run '^TestDecisionHost$' ./internal/management
PGDATABASE=za_inbox ZA40_INBOX_UPGRADE=1 go test -count=1 -race -run '^TestInboxUpgrade$' ./adapters/freehand
PGDATABASE=za_queue ZAGENT_QUEUE_TEST=1 go test -count=1 -race -run '^TestQueue$' ./internal/scheduler
