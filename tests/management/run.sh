#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
: "${PGPASSWORD:?}" "${PGPORT:?}" "${ZAGENT_SOCKET:?}" "${ZAGENT_IMAGE:?}"
export PGHOST=127.0.0.1 PGUSER=postgres
export PGDATABASE="za37_$$_$RANDOM"
export BIN
BIN=$(mktemp -d)
cleanup() {
  if [[ -n ${management_created:-} ]]; then dropdb "$PGDATABASE"; fi
  rm -rf "$BIN"
}
trap cleanup EXIT
go version
node -v
docker -H "unix://$ZAGENT_SOCKET" version --format '{{.Server.Version}}'
go build -o "$BIN/" ./cmd/...
createdb "$PGDATABASE"
management_created=1
psql -XAtc 'select version()'
node web/acceptance.mjs
