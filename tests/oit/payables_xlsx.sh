#!/usr/bin/env bash
# #45 acceptance only. Own a temporary socket-only database and loopback server.
set -euo pipefail
case "${1:-}" in
  ""|--summary) export ZA45_MODE="${1:-full}" ;;
  *) exit 2 ;;
esac
cd "$(dirname "$0")/../.."
python3 -c 'import openpyxl, xlsxwriter; print("openpyxl", openpyxl.__version__, "xlsxwriter", xlsxwriter.__version__)'
tmp=$(mktemp -d /tmp/za45-test.XXXXXXXX)
pid=
cleanup() {
  if [[ -n $pid ]]; then
    kill -INT "$pid" 2>/dev/null || true
    wait "$pid" || true
  fi
  if [[ -f "$tmp/db/postmaster.pid" ]]; then pg_ctl -D "$tmp/db" -m fast stop; fi
  rm -r "$tmp"
}
trap cleanup EXIT
# Read the exact #72 synthetic fixture without requiring its working tree.
git show 1899d3edcb531191b7706bdd16d8dcbd43a2c6ed:tests/oit/payables.sql >"$tmp/payables.sql"
(cd "${OIT_SRC:-../oit-go}" && go build -mod=readonly -o "$tmp/oit" ./cmd/oit)
build=$(go version -m "$tmp/oit" | grep -E 'go1\.|vcs\.')
echo "$build"
grep -Fq 'vcs.modified=false' <<<"$build"
initdb -D "$tmp/db" --no-locale -E UTF8 -A trust >"$tmp/init"
pg_ctl -D "$tmp/db" -l "$tmp/postgres.log" -o "-k $tmp -h ''" start
local_env=(env -i PATH="$PATH" PGHOST="$tmp" PGDATABASE=postgres)
"${local_env[@]}" psql -XqAt -c 'SELECT version()'
(cd tests/oit && "${local_env[@]}" psql -Xq -v ON_ERROR_STOP=1 -v amount=11.25 -f identity.sql -f - -f payables_xlsx.sql <"$tmp/payables.sql")
ZA39_PORT=$(python3 -c 'import socket
with socket.socket() as s:
    s.bind(("127.0.0.1", 0))
    print(s.getsockname()[1])')
export ZA39_PORT
cat >"$tmp/config" <<JSON
{"listen":"127.0.0.1:$ZA39_PORT","ledgers":[{"id":"east","partyLedgers":true,"driver":"postgres","schema":"isolated","dsn":"dbname=postgres"}]}
JSON
"${local_env[@]}" "$tmp/oit" -config "$tmp/config" >"$tmp/server.log" 2>&1 &
pid=$!
for i in {1..100}; do
  kill -0 "$pid"
  if curl --noproxy '*' -fs --max-time 1 "http://127.0.0.1:$ZA39_PORT/healthz" >/dev/null; then break; fi
  if [[ $i == 100 ]]; then echo "oit-go startup failed" >&2; exit 1; fi
  sleep .05
done
kill -0 "$pid"
ZA45_MODEL=$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["browserModelVersion"])' "${OIT_SRC:-../oit-go}/contracts/manifest.json")
ZA45_MODEL="$ZA45_MODEL" ZA45_DIR="$tmp" NO_PROXY='*' go test -count=1 -race -v -run '^TestPayablesXLSX$' ./tests/oit
