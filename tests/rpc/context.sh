#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
: "${ZAGENT_SOCKET:?use a dedicated empty engine}"
export DOCKER_HOST="unix://$ZAGENT_SOCKET"
unset DOCKER_CONTEXT
test -z "$(docker ps -aq)"
umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/za56.XXXXXXXX")
trap 'rm -r "$tmp"' EXIT
export TMPDIR=$tmp
tree=$(git merge-tree --write-tree HEAD d28af43b4104ada29df31f835c84c91af9cd0831)
mkdir "$tmp/src"
git archive "$tree" | tar xf - -C "$tmp/src"
git clone -q --shared --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach afb98ecafd196ab84483df399cad1191408ff92a
git show ef6966167acd997239878dec56d458b8e27f7e56:tests/rpc/testdata/history.go.inc >"$tmp/src/tests/rpc/install.inc"
cd -P "$tmp/src"
go build -o "$tmp/first" ./cmd/zagent-first-install
export ZA49_FIRST="$tmp/first" ZAGENT_RPC_GATEWAY=https://gateway.test/v1
ZAGENT_PI_IMAGE=$(docker image inspect -f '{{.Id}}' za56:host)
export ZAGENT_PI_IMAGE
python3 -B -m tests.rpc.context
