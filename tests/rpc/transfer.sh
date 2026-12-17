#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
repo=$PWD
queue=662bcdf0395ef16d526e69ab1ccd50246905a69b
attempt=cd3a0b2efb3427db04695c207b145f45dfe2c743
source tests/rpc/integration.bash eb87d52e66625120d9b67f8a699b41325b37974c 7c31386c0200c1d895a436dac12e310b9c5b155e
git -C "$repo" diff 2d9d04f921be16fcb2d53fe3978a407c43f2bcb5 "$queue" -- internal/scheduler | git apply
git -C "$repo" diff 4dee9d63bbd6297ebd3ebcf1fdeda7ad28075e0f "$attempt" -- internal/organization | git apply
# Run only D's pinned resume driver generator, with its real login and acceptance.
sed -n '/^import sys$/,/^Path(f"internal.*dispatch_test.go/p' tests/management/report.sh | python3 - resume
python3 - <<'PY'
from pathlib import Path
driver = Path("internal/management/dispatch_test.go")
src = driver.read_text()
src = src[:src.index("send(original, top, expected, false)")]
# Use only the new executor for the report. Submitted turns need completion evidence.
src = src.replace("send(original, top, expected, true)", "")
src = src[:src.index("finish := func")] + src[src.index("type summary struct"):]
src = src.replace('Amount: "marker"', 'Amount: "pong-handoff"')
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
