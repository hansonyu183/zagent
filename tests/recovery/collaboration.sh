#!/usr/bin/env bash
# Run against a dedicated disposable local cluster. Combine #122 only in the archive.
set -euo pipefail
source "$(dirname "$0")/integration.bash" f47fd6ebbf638b10aff7b0d1ab69df1a20ae6dc7 7c31386c0200c1d895a436dac12e310b9c5b155e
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
                  .replace("decided_by FROM", "decided_by,decided_at,stopped_at FROM")
                  .replace("./internal/collaboration", "-run '^TestCollaborationRollback$' ./internal/recovery"))
PY
tests/management/collaboration.sh | tee "$tmp/result"
grep -q '^--- PASS: TestCollaborationRollback ' "$tmp/result"
