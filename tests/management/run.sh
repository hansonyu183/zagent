#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
: "${PGPASSWORD:?}" "${PGPORT:?}"
case ${1:-} in
  scope) unset ZAGENT_SOCKET ZAGENT_IMAGE ;;
  "") : "${ZAGENT_SOCKET:?}" "${ZAGENT_IMAGE:?}" ;;
  *) exit 2 ;;
esac
export PGHOST=127.0.0.1 PGUSER=postgres
export PGDATABASE="za37_$$_$RANDOM"
export LEDGER_DB="${PGDATABASE}_ledger"
OIT_SRC=${OIT_SRC:-../oit-go}
export BIN
BIN=$(mktemp -d)
cleanup() {
  if [[ -n ${oit_pid:-} ]]; then
    kill "$oit_pid" 2>/dev/null || true
    wait "$oit_pid" || true
  fi
  if [[ -n ${grants_created:-} ]]; then dropdb "${PGDATABASE}_grants"; fi
  if [[ -n ${ledger_created:-} ]]; then dropdb "$LEDGER_DB"; fi
  if [[ -n ${management_created:-} ]]; then dropdb "$PGDATABASE"; fi
  rm -rf "$BIN"
}
trap cleanup EXIT
go version
node -v
git -C "$OIT_SRC" rev-parse HEAD
if [[ ${1:-} == scope ]]; then
  go build -o "$BIN/" ./cmd/zagent ./cmd/zagentctl
else
  docker -H "unix://$ZAGENT_SOCKET" version --format '{{.Server.Version}}'
  go build -o "$BIN/" ./cmd/...
fi
(cd "$OIT_SRC" && go build -o "$BIN/oit" ./cmd/oit)
createdb "$PGDATABASE"
management_created=1
createdb "$LEDGER_DB"
ledger_created=1
psql -XAtc 'select version()'
umask 077
cat >"$BIN/config" <<JSON
{"listen":"127.0.0.1:18737","ledgers":[{"id":"trial","driver":"postgres","schema":"isolated","dsn":"dbname=$LEDGER_DB sslmode=disable"}]}
JSON
if [[ ${1:-} == scope ]]; then
  psql -Xq -d "$LEDGER_DB" -v ON_ERROR_STOP=1 -f tests/management/ledger.sql -f tests/management/directory.sql
  "$BIN/oit" -config "$BIN/config" &
else
  createdb "${PGDATABASE}_grants"
  grants_created=1
  psql -Xq -d "${PGDATABASE}_grants" -v ON_ERROR_STOP=1 -f "$OIT_SRC/internal/agentgrant/schema.sql"
  psql -Xq -d "$LEDGER_DB" -v ON_ERROR_STOP=1 -v amount=11.25 -f tests/oit/identity.sql -f tests/management/directory.sql
  openssl rand -hex 32 >"$BIN/caller"
  openssl rand 32 >"$BIN/seal"
  OIT_AGENT_DSN="dbname=${PGDATABASE}_grants" OIT_AGENT_KEY="$(cat "$BIN/caller")" "$BIN/oit" -config "$BIN/config" &
fi
oit_pid=$!
for i in {1..100}; do
  if curl --noproxy '*' -fs http://127.0.0.1:18737/healthz >/dev/null; then break; fi
  sleep .1
done
kill -0 "$oit_pid"
node web/acceptance.mjs "$@"
