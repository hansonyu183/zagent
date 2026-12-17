#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
umask 077
tmp=$(mktemp -d /tmp/za51.XXXXXXXX)
trap 'rm -r "$tmp"' EXIT
tree=$(git merge-tree --write-tree HEAD b6e73f79722e516bb2e182bd456d73d23a3c96bb)
mkdir "$tmp/src"
git archive "$tree" | tar xf - -C "$tmp/src"
git clone -q --shared --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit" TMPDIR="$tmp"
git -C "$OIT_SRC" checkout -q --detach 04b3cc715a6f0b4ba0f1b26a7610d875d054a4b7
cd -P "$tmp/src"
cp tests/recovery/testdata/task.go internal/scheduler/
sed -i.bak 's/"trial"/"east"/g' tests/management/testdata/collab_sign.go
ZA39_BIN=$tmp src=$OIT_SRC pin=225a0a465a8a6fc81c84e1dda63d3ac1e238560a
source tests/management/signer.bash

# In the disposable archive reuse #136's host, finance login and SQL assertion.
# Substitute the collaboration scenario for its personal catalogue/visibility tests.
python3 -B - <<'PY'
from pathlib import Path

probe = Path("tests/oit/testdata/settlement_test.go")
src = probe.read_text()
prefix = src[:src.index("catalog, p :=")].replace('"slices"', '''"fmt"
    "github.com/hansonyu183/zagent/internal/collaboration"
    "github.com/hansonyu183/zagent/internal/scheduler"
    "github.com/jackc/pgx/v5"''')
compare = src[src.index("var fact oit.Allocation"):src.index("// A visible row")]
test = Path("tests/management/testdata/allocation.go.inc").read_text()
probe.write_text(prefix + test.replace("// COMPARE", compare))
helper = Path("internal/collaboration/signer_test.go").read_text()
Path("cmd/oit-tools/signer_test.go").write_text(helper.replace("package collaboration_test", "package main")
    .replace('os.Getenv("ZA39_BIN")', 'os.Getenv("PGHOST")')
    .replace('filepath.Join(dir, "signer")', 'filepath.Join(dir, "..", "signer")'))
PY
GOFLAGS=-tags=collaboration python3 -B -m tests.oit.payment_flows
