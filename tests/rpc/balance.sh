#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
upstream=$(cd "${OIT_SRC:-../oit-go}" && pwd)
source tests/rpc/integration.bash c2e7678b16ab77e33be86e31cb7257e554854b28 225a0a465a8a6fc81c84e1dda63d3ac1e238560a
# Only the private employee signer uses #263. The tool checks the separate
# published report revision via git, so it needs a clean checkout.
python3 tests/management/testdata/collab_overlay.py "$tmp"
(cd "$OIT_SRC" && go build -mod=readonly -overlay="$tmp/overlay.json" -o "$tmp/signer" ./cmd/oit)
git clone -q --shared --no-checkout "$upstream" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach ea08acba9e6d05593c5d36a7763633fa7bd57b17
# Use D's generator up to the permission matrix. Keep its original signed
# scope, worker login, online query, release gate, SQL and browser cross-check.
sed -n '/^import sys$/,/^Path("internal.*balance_test.go/p' tests/management/balance.sh |
    python3 - internal/collaboration/request_test.go
sed 's/^package collaboration_test$/package rpc_test/' internal/collaboration/signer_test.go > tests/rpc/signer_test.go
python3 - <<'PY'
from pathlib import Path
src = Path("internal/collaboration/balance_test.go").read_text()
prefix = src[:src.index('id, shown := ask(')].rstrip()
prefix = prefix.replace("package collaboration_test", "package rpc_test")
prefix = prefix.replace("import (", '''import (
    "github.com/hansonyu183/zagent/adapters/freehand"
    "github.com/hansonyu183/zagent/internal/freehandhost"''', 1)
prefix = prefix.replace("+collaboration.Schema)", "+collaboration.Schema+scheduler.TaskSchema)")
prefix = prefix.replace('q.Action == "signal"', 'q.Action == "signal" || q.Action == "resume"')
prefix = prefix.replace("key, sign := signer(t)", 'checkpoint(t, "bound")\n key, sign := signer(t)')
proof = src[src.index("ledger, err := pgx.Connect"):src.index("api(oittest.BrowserLogin")]
proof = proof.replace('name+"_east"', 'name+"_trial"')
# The pinned API probe uses Go 1.24 rand.Text. Keep this module on Go 1.23.
proof = proof.replace("rand.Text()[:16]", "nonce[:]")
rpc = Path("tests/rpc/testdata/collaboration.go").read_text()
checkpoint = rpc[rpc.index("func checkpoint("):rpc.index("type trial struct")]
body = Path("tests/rpc/testdata/balance.go.inc").read_text()
Path("tests/rpc/balance_test.go").write_text(prefix + "\n" + body + proof + "}\n" +
    "func TestMain(m *testing.M) { oittest.Run(m) }\n" + checkpoint)
PY
go vet -tags collaboration ./tests/rpc
python3 -B -m tests.rpc.balance
