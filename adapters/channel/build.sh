#!/usr/bin/env bash
# Assemble the trusted employee programs without modifying the OIT checkout.
set -euo pipefail
umask 077
out=${1:?supply a new output directory}
src=${OIT_SRC:?set OIT_SRC to the local oit-go repository}
revision=6bc849fb1b91ef70029fd9c8af1590bcbbae3c6d
project=$(cd "$(dirname "$0")/../.." && pwd -P)
work=$(mktemp -d)
trap 'rm -r "$work"' EXIT
mkdir "$work/oit"
git -C "$src" archive "$revision" | tar xf - -C "$work/oit"
mkdir "$out"
out=$(cd "$out" && pwd -P)
cd "$work"
unset GOWORK
go work init "$project" ./oit ./oit/employeehost
export GOWORK="$PWD/go.work"
go build -trimpath -o "$out/" ./oit/cmd/oit-desk ./oit/employeehost/cmd/employee \
    github.com/hansonyu183/zagent/cmd/zagent-presence
cp oit/internal/firstsend/schema.sql "$out/channel.sql"
go run github.com/hansonyu183/zagent/adapters/channel/schema > "$out/inbox.sql"
