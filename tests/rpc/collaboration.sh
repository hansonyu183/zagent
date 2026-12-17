#!/usr/bin/env bash
# Unlike tests/recovery/integration.bash the driver provisions its own PostgreSQL and ports.
set -euo pipefail
cd "$(dirname "$0")/../.."
umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/za49.XXXXXXXX")
trap 'rm -r "$tmp"' EXIT
export TMPDIR=$tmp
tree=$(git merge-tree --write-tree HEAD 5f80bd3f1d96edd01e40ef306f7166a3096a70d6)
mkdir "$tmp/src"
git archive "$tree" | tar -xf - -C "$tmp/src"
git clone -q --shared --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach 7c31386c0200c1d895a436dac12e310b9c5b155e
cd -P "$tmp/src"
cp tests/recovery/testdata/task.go internal/scheduler/task.go
cp tests/rpc/testdata/collaboration.go tests/rpc/collaboration_test.go
go vet -tags collaboration ./tests/rpc
python3 -B -m tests.rpc.collaboration "$@"
