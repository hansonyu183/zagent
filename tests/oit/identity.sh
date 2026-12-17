#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
: "${PGHOST:?use an isolated local PostgreSQL instance}"
tmp=$(mktemp -d)
db="za39_$$_$RANDOM"
created=()
cleanup() {
  for name in "${created[@]}"; do dropdb "$name"; done
  rm -r "$tmp"
}
trap cleanup EXIT
for name in "$db" "${db}_east" "${db}_west" "${db}_grants" "${db}_org"; do
  createdb "$name"
  created+=("$name")
done
psql -XqAt -d "$db" -c 'SELECT version()'
psql -Xq -d "${db}_east" -v ON_ERROR_STOP=1 -v amount=11.25 -f tests/oit/identity.sql
psql -Xq -d "${db}_east" -v ON_ERROR_STOP=1 -c "SET search_path=isolated" -f tests/oit/payables.sql
psql -Xq -d "${db}_west" -v ON_ERROR_STOP=1 -v amount=22.50 -f tests/oit/identity.sql
(cd "${OIT_SRC:-../oit-go}" && go build -o "$tmp/oit" ./cmd/oit)
go version -m "$tmp/oit" | grep -E 'go1\.|vcs\.'
cat >"$tmp/config" <<JSON
{"listen":"127.0.0.1:39319","ledgers":[
{"id":"east","partyLedgers":true,"driver":"postgres","schema":"isolated","dsn":"dbname=${db}_east"},
{"id":"west","driver":"postgres","schema":"isolated","dsn":"dbname=${db}_west"}]}
JSON
psql -Xq -d "${db}_grants" -v ON_ERROR_STOP=1 -f "${OIT_SRC:-../oit-go}/internal/agentgrant/schema.sql"
ZA39_DATABASE="${db}_org" go test -count=1 -race -v ./internal/organization "$@"
ZA39_DATABASE="$db" ZA39_BIN="$tmp" go test -count=1 -race -v ./internal/oit "$@"
