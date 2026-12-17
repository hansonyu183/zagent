#!/usr/bin/env bash
# Use the published #72 setup and #120 binding trigger in a disposable tree.
set -euo pipefail
export ZA52_PORT=39561
cd "$(dirname "$0")/../.."
base=b8b83c2c0763a280207bed837772ada564bbb328
if [[ ${1:-} == transfer ]]; then
    export ZA52_PORT=39562
    base=998f1e92a732a989455e34cdf01ebbb4a8d12c3d
elif [[ ${1:-} == resume ]]; then
    export ZA52_PORT=39569
    base=662bcdf0395ef16d526e69ab1ccd50246905a69b
fi
setup=$(git show "$base:tests/recovery/integration.bash")
source /dev/stdin "$base" 7c31386c0200c1d895a436dac12e310b9c5b155e <<<"$setup"
cp tests/recovery/testdata/task.go internal/scheduler/
python3 - "${1:-}" <<'PY'
import sys
from pathlib import Path
src = Path("tests/oit/testdata/dispatch.go").read_text()
prefix = src[:src.index("root := attach(")].rstrip()
prefix = prefix.replace("import (", 'import (\n\t"github.com/hansonyu183/zagent/internal/dispatch"', 1)
body = Path("tests/management/testdata/report.go.inc").read_text()
target = "organization"
if sys.argv[1] in ("transfer", "resume"):
    target = "management"
    # The clean checkpoint contract requires an explicit scheduler resource.
    prefix = prefix.replace('Task: "delegate"', 'Task: "delegate", Resource: scheduler.Permission')
    prefix = prefix.replace("package organization_test", "package management")
    prefix = prefix.replace("import (", 'import (\n "bytes"; "crypto/rand"; "encoding/hex"; "net/http"; "net/http/httptest"', 1)
    login = Path("internal/management/transfer_test.go").read_text()
    auth = login[login.index("_, err = db.Exec(ctx, schema)"):login.index("var recipient, original")]
    if sys.argv[1] == "resume":
        # Scheduler-only tasks with no business tools or source calls.
        prefix = prefix[:prefix.index('const read =')] + prefix[prefix.index('agents :='):]
        prefix = prefix.replace("var token string", "")
        prefix = prefix[:prefix.index('if p.Operator == "worker"')] + prefix[prefix.index("check(commit(func(tx pgx.Tx)", prefix.index('if p.Operator == "worker"')):]
        body = (body[:body.index("expected :=")] + 'expected := summary{Amount: "marker"}\n' +
                body[body.index("send := func"):])
    body = body[:body.index("lead := attach(")] + auth + Path(f"tests/management/testdata/report_{sys.argv[1]}.go.inc").read_text()
Path(f"internal/{target}/dispatch_test.go").write_text(prefix + "\n" + body)
runner = Path("tests/oit/identity.sh").read_text()
if sys.argv[1] == "resume":
    runner = runner.replace("-tags collaboration ", "-tags collaboration,transfer ")
Path("tests/management/run_report.sh").write_text(runner.replace("./internal/organization)", f"./internal/{target})"))
PY
bash tests/management/run_report.sh dispatch | tee "$tmp/result"
grep -q '^--- PASS: TestPersonnelDispatch ' "$tmp/result"
