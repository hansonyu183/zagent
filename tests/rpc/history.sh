#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
: "${ZAGENT_SOCKET:?use a dedicated empty engine}"
export DOCKER_HOST="unix://$ZAGENT_SOCKET"
unset DOCKER_CONTEXT
test -z "$(docker ps -aq)"
umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/za49.XXXXXXXX")
trap 'rm -r "$tmp"' EXIT
export TMPDIR=$tmp
tree=$(git merge-tree --write-tree HEAD d28af43b4104ada29df31f835c84c91af9cd0831)
mkdir "$tmp/src"
git archive "$tree" | tar xf - -C "$tmp/src"
git archive a821c9f838948c6d7d9b89710898f28b36dcbd5a internal/collaboration \
  tests/management/{history.py,history.sh,signer.bash,testdata/history.go.inc,testdata/collab_overlay.py,testdata/collab_sign.go} |
  tar xf - -C "$tmp/src"
# Keep D's upstream pins, signing fixture, overlay and Freehand input assertions.
sed -n '/^git clone /,/^export ZA51_SIGNER/p' "$tmp/src/tests/management/history.sh" > "$tmp/setup"
source "$tmp/setup"
go build -o "$tmp/first" ./cmd/zagent-first-install
export ZA49_FIRST="$tmp/first" ZAGENT_RPC_GATEWAY=https://gateway.test/v1
ZAGENT_PI_IMAGE=$(docker image inspect -f '{{.Id}}' za49:host-pi)
export ZAGENT_PI_IMAGE
sed '/^    overlay(root)$/a\
    from tests.rpc.history import extend; extend(root, env)
' tests/management/history.py > tests/rpc/history_probe.py
python3 -B -m tests.rpc.history_probe
