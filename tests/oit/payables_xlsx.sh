#!/usr/bin/env bash
# #45 acceptance only. Own a temporary socket-only database and loopback server.
set -euo pipefail
case "${1:-}" in
  ""|--summary) export ZA45_MODE="${1:-full}" ;;
  *) exit 2 ;;
esac
cd "$(dirname "$0")/../.."
python3 -c 'import openpyxl, xlsxwriter; print("openpyxl", openpyxl.__version__, "xlsxwriter", xlsxwriter.__version__)'
tmp=$(mktemp -d "${TMPDIR:-/tmp}/za45-test.XXXXXXXX")
cleanup() {
  if [[ -f "$tmp/db/postmaster.pid" ]]; then pg_ctl -D "$tmp/db" -m fast stop; fi
  rm -r "$tmp"
}
trap cleanup EXIT
unset PGSERVICE PGHOSTADDR PGPORT PGUSER PGDATABASE PGOPTIONS
export PGHOST="$tmp"
initdb -D "$tmp/db" --no-locale -E UTF8 -A trust >"$tmp/init"
pg_ctl -D "$tmp/db" -l "$tmp/postgres.log" -o "-k $tmp -h ''" start
tests/oit/identity.sh dx freehand
