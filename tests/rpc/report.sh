#!/usr/bin/env bash
# Only the disposable driver depends on D's unpublished report gate.
set -euo pipefail
cd "$(dirname "$0")/../.."
umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/za49.XXXXXXXX")
trap 'rm -r "$tmp"' EXIT
export TMPDIR=$tmp
tree=$(git merge-tree --write-tree HEAD c2e7678b16ab77e33be86e31cb7257e554854b28)
mkdir "$tmp/src" "$tmp/oit"
git archive "$tree" | tar -xf - -C "$tmp/src"
git -C "${OIT_SRC:-../oit-go}" archive 7c31386c0200c1d895a436dac12e310b9c5b155e | tar -xf - -C "$tmp/oit"
export OIT_SRC="$tmp/oit"
cd -P "$tmp/src"
cp tests/recovery/testdata/task.go internal/scheduler/task.go
# Use the same #72 setup as tests/management/report.sh and its actual
# readOwn/send helpers. Leave D's separate permission matrix out of this run.
python3 - <<'PY'
from pathlib import Path
base = Path("tests/oit/testdata/dispatch.go").read_text()
prefix = base[:base.index("root := attach(")].replace("package organization_test", "package rpc_test")
prefix = prefix.replace("import (", '''import (
    "fmt"
    "github.com/hansonyu183/zagent/internal/dispatch"
    "github.com/hansonyu183/zagent/internal/freehandhost"''', 1)
report = Path("tests/management/testdata/report.go.inc").read_text()
helpers = report[report.index("type summary struct"):report.index("sub := take(")]
rpc = Path("tests/rpc/testdata/collaboration.go").read_text()
checkpoint = rpc[rpc.index("func checkpoint("):rpc.index("type trial struct")]
body = Path("tests/rpc/testdata/report.go.inc").read_text()
Path("tests/rpc/report_test.go").write_text(prefix + helpers + body + checkpoint)
PY
go vet -tags collaboration ./tests/rpc
python3 -B -m tests.rpc.report
