#!/usr/bin/env bash
# Requires an isolated Docker engine with the #89 za40:local image.
set -euo pipefail
cd "$(dirname "$0")/../.."
: "${DOCKER_HOST:?use a dedicated engine}"
umask 077
tmp=$(mktemp -d)
trap 'rm -r "$tmp"' EXIT
tree=$(git merge-tree --write-tree HEAD d28af43b4104ada29df31f835c84c91af9cd0831)
mkdir "$tmp/src"
git archive "$tree" | tar xf - -C "$tmp/src"
git clone -q --shared --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach afb98ecafd196ab84483df399cad1191408ff92a
cd -P "$tmp/src"
cp tests/recovery/testdata/task.go internal/scheduler/
# Same isolated ledger and employee as the #89 collection.
sed -i.bak 's/"trial"/"west"/g' tests/management/testdata/collab_sign.go
ZA39_BIN=$tmp src=$OIT_SRC pin=225a0a465a8a6fc81c84e1dda63d3ac1e238560a
source tests/management/signer.bash
export ZA51_SIGNER="$tmp/signer"
python3 -B -m tests.management.history
