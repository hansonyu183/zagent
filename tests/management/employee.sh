#!/usr/bin/env bash
# Build the isolated OIT employee fixture from the exact #245 tree. No checkout edits.
set -euo pipefail
cd "$(dirname "$0")/../.."
[[ ${PGHOST:-} == 127.0.0.1 && -n ${PGPORT:-} ]] || { echo 'dedicated local PostgreSQL required' >&2; exit 1; }
umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/employee.XXXXXXXX")
trap 'rm -r "$tmp"' EXIT
mkdir "$tmp/source"
git -C "${OIT_SRC:-../oit-go}" archive 29df54019e8692fb668f0454d8875a0deccf6f7d | tar -xf - -C "$tmp/source"
python3 - "$tmp" <<'PY'
import json, pathlib, sys
tmp = pathlib.Path(sys.argv[1]).resolve()
api = tmp / 'source/cmd/oit/httpapi'
router = api / 'router.go'
src = router.read_text()
anchor = 'session := h.routes(deps)'
if src.count(anchor) != 1:
    raise SystemExit('missing OIT session setup')
(tmp / 'router.go').write_text(src.replace(anchor, anchor + '\n\trunEmployeeFixture(h, session)'))
(tmp / 'overlay.json').write_text(json.dumps({'Replace': {
    str(router): str(tmp / 'router.go'),
    str(api / 'employee_fixture.go'): str(pathlib.Path('tests/management/testdata/employee.go').resolve()),
}}))
PY
export ZA46_EMPLOYEE_BIN="$tmp/employee"
(cd -P "$tmp/source" && go build -mod=readonly -overlay="$tmp/overlay.json" -o "$ZA46_EMPLOYEE_BIN" ./cmd/oit)
if [[ $# == 0 ]]; then
  export OIT_SRC="$tmp/source"
  set -- tests/oit/identity.sh employee
fi
"$@"
