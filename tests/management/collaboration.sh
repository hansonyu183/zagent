#!/usr/bin/env bash
# Dedicated local PostgreSQL only. Reuse the existing synthetic OIT login fixture.
set -euo pipefail
cd "$(dirname "$0")/../.."
[[ ${PGHOST:-} == 127.0.0.1 && -n ${PGPORT:-} ]] || exit 2
if [[ ${1:-} == transfer ]]; then
  for mode in files selected all withdraw; do ZA57_MODE="$mode" "$0"; done
  exit
fi
if [[ ${1:-} == signed-transfer ]]; then export ZA57_MODE=signed; fi
umask 077
export ZA39_PORT=39551 ZA39_DATABASE="za51_$$_$RANDOM"
suite=(./internal/collaboration)
if [[ -n ${ZA57_MODE:-} ]]; then
  export ZA39_PORT=39557
  suite=(-run '^TestTaskTransfer$' ./internal/management)
fi
ZA39_BIN=$(mktemp -d)
export ZA39_BIN
created=()
cleanup() {
  for db in ${created[@]+"${created[@]}"}; do dropdb "$db"; done
  rm -r "$ZA39_BIN"
}
trap cleanup EXIT
src=${OIT_SRC:-../oit-go}
if [[ ${1:-} == intent || ${ZA57_MODE:-} == signed ]]; then
  pin=225a0a465a8a6fc81c84e1dda63d3ac1e238560a
  git -C "$src" rev-parse "$pin^{commit}"
  mkdir "$ZA39_BIN/source"
  git -C "$src" archive "$pin" | tar xf - -C "$ZA39_BIN/source"
  src="$ZA39_BIN/source"
  python3 tests/management/testdata/collab_overlay.py "$ZA39_BIN"
  export ZA51_VECTOR="$src/tests/collabintent/testdata/intent-v1.json"
  (cd -P "$src" && go build -mod=readonly -overlay="$ZA39_BIN/overlay.json" -o "$ZA39_BIN/signer" ./cmd/oit)
else
  git -C "$src" rev-parse HEAD
fi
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
if [[ -n ${ZA57_MODE:-} ]]; then export ZA57_DATABASE=$ZA39_DATABASE; export -n ZA39_DATABASE; fi
go test -race -count=1 -v "${suite[@]}"
psql -XAt -v ON_ERROR_STOP=1 -d "$ZA39_DATABASE" <<'SQL'
SELECT r.requester,r.responder,r.state,r.decided_by,t.owner,c.paused,b.plan,b.occurrence,b.state
FROM collaboration_requests r
JOIN collaboration_tasks t ON t.id=r.task_id
LEFT JOIN collaboration_current_tasks c ON c.id=t.id
JOIN scheduler_batches b ON (b.id,b.agent,b.plan,b.occurrence)=(t.batch_id,t.agent,t.plan,t.occurrence)
ORDER BY r.created_at;
SQL
