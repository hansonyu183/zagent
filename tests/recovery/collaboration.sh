#!/usr/bin/env bash
# Run against a dedicated disposable local cluster. Combine #122 only in the archive.
set -euo pipefail
cd "$(dirname "$0")/../.."
[[ ${PGHOST:-} == 127.0.0.1 && -n ${PGPORT:-} && -n ${ZA52_PORT:-} ]]
umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/za52.XXXXXXXX")
trap 'rm -r "$tmp"' EXIT
export TMPDIR=$tmp
tree=$(git merge-tree --write-tree HEAD f47fd6ebbf638b10aff7b0d1ab69df1a20ae6dc7)
mkdir "$tmp/src"
git archive "$tree" | tar -xf - -C "$tmp/src"
git clone -q --shared --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach 7c31386c0200c1d895a436dac12e310b9c5b155e
cd -P "$tmp/src"
python3 - <<'PY'
from pathlib import Path

# Keep #122's real account setup and Ask, Decide and disclosure assertions.
src = Path("internal/collaboration/request_test.go").read_text()
fixture = (src[src.index("denied := func"):src.index("db, err := pgxpool.New")] +
           src[src.index("_, err = db.Exec"):src.index("for _, from :=")])
test = Path("tests/recovery/testdata/collaboration.go").read_text()
Path("internal/recovery/collaboration_test.go").write_text(
    test.replace("// INSERT COLLABORATION FIXTURE", fixture))
script = Path("tests/management/collaboration.sh")
script.write_text(script.read_text().replace("ZA39_PORT=39551", 'ZA39_PORT="$ZA52_PORT"')
                  .replace("./internal/collaboration", "-run '^TestCollaborationRollback$' ./internal/recovery"))
PY
tests/management/collaboration.sh | tee "$tmp/result"
grep -q '^--- PASS: TestCollaborationRollback ' "$tmp/result"
