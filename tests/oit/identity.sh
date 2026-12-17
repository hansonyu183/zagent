#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
: "${PGHOST:?use an isolated local PostgreSQL instance}"
case "${1:-identity}" in
  identity) export ZA39_PORT=39319; suite=(./internal/oit) ;;
  recovery) export ZA39_PORT=39552; suite=(-run '^TestOITRecovery$' ./internal/recovery) ;;
  configuration) export ZA39_PORT=39526 ZAGENT_CONFIG_RESTORE_TEST=1; suite=(-run '^TestConfigurationRecovery$' ./internal/recovery) ;;
  confirmation) export ZA39_PORT=39467; suite=(-run '^TestABConfirmation$' ./internal/management) ;;
  employee) export ZA39_PORT=39466; suite=(-run '^TestEmployeeDecision$' ./internal/management) ;;
  reconcile) export ZA39_PORT=39468; suite=(-run '^TestReconcile$' ./internal/management) ;;
  *) exit 2 ;;
esac
tmp=$(mktemp -d "${TMPDIR:-/tmp}/za39.XXXXXXXX")
db="za39_$$_$RANDOM"
created=()
cleanup() {
  for name in "${created[@]}"; do dropdb "$name"; done
  rm -r "$tmp"
}
trap cleanup EXIT
for name in "$db" "${db}_east" "${db}_west" "${db}_grants"; do
  createdb "$name"
  created+=("$name")
done
if [[ "${1:-}" == recovery ]]; then
  go build -race -o "$tmp/ab-check" ./cmd/zagent-ab-check
fi
psql -XqAt -d "$db" -c 'SELECT version()'
psql -Xq -d "${db}_east" -v ON_ERROR_STOP=1 -v amount=11.25 -f tests/oit/identity.sql
psql -Xq -d "${db}_west" -v ON_ERROR_STOP=1 -v amount=22.50 -f tests/oit/identity.sql
(cd "${OIT_SRC:-../oit-go}" && go build -mod=readonly -o "$tmp/oit" ./cmd/oit)
go version -m "$tmp/oit" | grep -E 'go1\.|vcs\.'
cat >"$tmp/config" <<JSON
{"listen":"127.0.0.1:$ZA39_PORT","ledgers":[
{"id":"east","driver":"postgres","schema":"isolated","dsn":"dbname=${db}_east"},
{"id":"west","driver":"postgres","schema":"isolated","dsn":"dbname=${db}_west"}]}
JSON
psql -Xq -d "${db}_grants" -v ON_ERROR_STOP=1 -f "${OIT_SRC:-../oit-go}/internal/agentgrant/schema.sql"
ZA39_DATABASE="$db" ZA39_BIN="$tmp" go test -count=1 -race -v "${suite[@]}"
