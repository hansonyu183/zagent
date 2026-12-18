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
mkdir "$tmp/src"
git archive HEAD | tar xf - -C "$tmp/src"
git archive d28af43b4104ada29df31f835c84c91af9cd0831 tests/freehand adapters/freehand/history.py | tar xf - -C "$tmp/src"
git clone -q --shared --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach afb98ecafd196ab84483df399cad1191408ff92a
cd -P "$tmp/src"
go build -o "$tmp/first" ./cmd/zagent-first-install
export ZA49_FIRST="$tmp/first" ZAGENT_RPC_GATEWAY=https://gateway.test/v1
ZAGENT_PI_IMAGE=$(docker image inspect -f '{{.Id}}' za56:host)
export ZAGENT_PI_IMAGE
python3 -B -m tests.rpc.context
