#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
source tests/rpc/integration.bash 6d85533ae1b038b98c00e03bd3a2ff82aaffdf3c 225a0a465a8a6fc81c84e1dda63d3ac1e238560a
cp tests/rpc/testdata/collaboration.go tests/rpc/collaboration_test.go
# Reuse D's private pipe client and no-listener overlay. Each test employee
# has a separate binary with a fixed login, never an operator from the proof.
sed 's/^package collaboration_test$/package rpc_test/' internal/collaboration/signer_test.go > tests/rpc/signer_test.go
cp tests/management/testdata/collab_overlay.py "$tmp/"
python3 "$tmp/collab_overlay.py" "$tmp"
for operator in worker manager; do
  sed "s/\"worker\"/\"$operator\"/" tests/management/testdata/collab_sign.go > "$tmp/collab_sign.go"
  (cd "$OIT_SRC" && go build -mod=readonly -overlay="$tmp/overlay.json" -o "$tmp/$operator" ./cmd/oit)
done
go vet -tags collaboration ./tests/rpc
python3 -B -m tests.rpc.collaboration "$@"
