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
if [[ ${1:-} == intent || ${1:-} == balance ]]; then
  pin=225a0a465a8a6fc81c84e1dda63d3ac1e238560a
  git -C "$src" rev-parse "$pin^{commit}"
  mkdir "$ZA39_BIN/source"
  git -C "$src" archive "$pin" | tar xf - -C "$ZA39_BIN/source"
  src="$ZA39_BIN/source"
  python3 tests/management/testdata/collab_overlay.py "$ZA39_BIN"
  export ZA51_VECTOR="$src/tests/collabintent/testdata/intent-v1.json"
  (cd -P "$src" && go build -mod=readonly -overlay="$ZA39_BIN/overlay.json" -o "$ZA39_BIN/signer" ./cmd/oit)
  if [[ $1 == balance ]]; then
    src=$OIT_SRC
    export ZA39_PORT=$ZA52_PORT
    go build -o "$ZA39_BIN/oit-tools" ./cmd/oit-tools
  fi
else
  git -C "$src" rev-parse HEAD
fi
(cd "$src" && go build -mod=readonly -o "$ZA39_BIN/oit" ./cmd/oit)
for db in "$ZA39_DATABASE" "${ZA39_DATABASE}_grants" "${ZA39_DATABASE}_ledger"; do
  createdb "$db"
  created+=("$db")
done
psql -Xq -v ON_ERROR_STOP=1 -d "${ZA39_DATABASE}_grants" -f "$src/internal/agentgrant/schema.sql"
features=
suite=()
ledger=( -f tests/management/ledger.sql )
if [[ ${1:-} == balance ]]; then
  ledger=( -v amount=11.25 -f tests/oit/identity.sql -f tests/oit/ds_012.sql )
  features=',"reports":true,"partyLedgers":true'
  suite=(-run '^TestBalance$')
fi
psql -Xq -v ON_ERROR_STOP=1 -d "${ZA39_DATABASE}_ledger" "${ledger[@]}"
cat >"$ZA39_BIN/config" <<JSON
{"listen":"127.0.0.1:$ZA39_PORT","ledgers":[{"id":"trial","driver":"postgres","schema":"isolated","dsn":"dbname=${ZA39_DATABASE}_ledger sslmode=disable"$features}]}
JSON
go test -race -count=1 -v ${suite[@]+"${suite[@]}"} ./internal/collaboration
psql -XAt -v ON_ERROR_STOP=1 -d "$ZA39_DATABASE" <<'SQL'
SELECT r.requester,r.responder,r.state,r.decided_by,t.owner,t.paused,b.plan,b.occurrence,b.state
FROM collaboration_requests r
JOIN collaboration_tasks t ON t.id=r.task_id
JOIN scheduler_batches b ON (b.id,b.agent,b.plan,b.occurrence)=(t.batch_id,t.agent,t.plan,t.occurrence)
ORDER BY r.created_at;
SQL
