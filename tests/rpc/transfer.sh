#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
repo=$PWD
queue=662bcdf0395ef16d526e69ab1ccd50246905a69b
source tests/rpc/integration.bash 9108f9cf8c841fc6aee8915775e0effb19a6c0ec 7c31386c0200c1d895a436dac12e310b9c5b155e
git -C "$repo" diff 2d9d04f921be16fcb2d53fe3978a407c43f2bcb5 "$queue" -- internal/scheduler | git apply
# Run only D's pinned resume driver generator, with its real login and acceptance.
sed -n '/^import sys$/,/^Path(f"internal.*dispatch_test.go/p' tests/management/report.sh | python3 - resume
python3 - <<'PY'
from pathlib import Path
driver = Path("internal/management/dispatch_test.go")
src = driver.read_text()
src = src[:src.index("send(original, top, expected, false)")]
src = src.replace("import (", '''import (
    "fmt"
    "github.com/hansonyu183/zagent/adapters/freehand"
    "github.com/hansonyu183/zagent/internal/freehandhost"''', 1)
src = src.replace("root := attach(", 'checkpoint(t, "bound")\n\troot := attach(', 1)
rpc = Path("tests/rpc/testdata/collaboration.go").read_text()
checkpoint = rpc[rpc.index("func checkpoint("):rpc.index("type trial struct")]
driver.write_text(src.rstrip() + "\n" + Path("tests/rpc/testdata/transfer.go.inc").read_text() + checkpoint)
PY
go vet -tags collaboration,transfer ./internal/management
python3 -B -m tests.rpc.transfer
