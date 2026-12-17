#!/usr/bin/env bash
# Dedicated local PostgreSQL only. Reuse the existing synthetic OIT login fixture.
set -euo pipefail
cd "$(dirname "$0")/../.."
[[ ${PGHOST:-} == 127.0.0.1 && -n ${PGPORT:-} ]] || exit 2
umask 077
export ZA39_PORT=39551 ZA39_DATABASE="za51_$$_$RANDOM"
ZA39_BIN=$(mktemp -d)
export ZA39_BIN
created=()
cleanup() {
  for db in ${created[@]+"${created[@]}"}; do dropdb "$db"; done
  rm -r "$ZA39_BIN"
}
trap cleanup EXIT
src=${OIT_SRC:-../oit-go}
git -C "$src" rev-parse HEAD
(cd "$src" && go build -mod=readonly -o "$ZA39_BIN/oit" ./cmd/oit)
for db in "$ZA39_DATABASE" "${ZA39_DATABASE}_grants" "${ZA39_DATABASE}_ledger"; do
  createdb "$db"
  created+=("$db")
done
psql -Xq -v ON_ERROR_STOP=1 -d "${ZA39_DATABASE}_grants" -f "$src/internal/agentgrant/schema.sql"
psql -Xq -v ON_ERROR_STOP=1 -d "${ZA39_DATABASE}_ledger" -f tests/management/ledger.sql
cat >"$ZA39_BIN/config" <<JSON
{"listen":"127.0.0.1:$ZA39_PORT","ledgers":[{"id":"trial","driver":"postgres","schema":"isolated","dsn":"dbname=${ZA39_DATABASE}_ledger sslmode=disable"}]}
JSON
go test -race -count=1 -v ./internal/collaboration
psql -XAt -v ON_ERROR_STOP=1 -d "$ZA39_DATABASE" -c 'SELECT requester,responder,state,decided_by FROM collaboration_requests ORDER BY created_at'
