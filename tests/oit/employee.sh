#!/usr/bin/env bash
# Run against committed B code and the exact unmerged #67 and #245 fixtures.
set -euo pipefail
cd "$(dirname "$0")/../.."
umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/ab43.XXXXXXXX")
trap 'rm -r "$tmp"' EXIT
d=42ecdd199740450a4ffb3127245646bdc23e75b9
oit=29df54019e8692fb668f0454d8875a0deccf6f7d
mkdir "$tmp/src"
git archive HEAD | tar -xf - -C "$tmp/src"
git archive "$d" cmd/zagent/main.go internal/management tests/management/{employee.sh,testdata/employee.go} tests/oit/{abprobe,fixture.go} | tar -xf - -C "$tmp/src"
git clone -q --no-local --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach "$oit"
cd "$tmp/src"
cp tests/oit/testdata/employee_test.go internal/management/ab_delivery_test.go
tests/management/employee.sh tests/oit/identity.sh employee-ab
