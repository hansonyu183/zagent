#!/usr/bin/env bash
# Historical #67/#245 signer regression only. Tools use #274.
set -euo pipefail
cd "$(dirname "$0")/../.."
umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/ab43.XXXXXXXX")
trap 'rm -r "$tmp"' EXIT
d=42ecdd199740450a4ffb3127245646bdc23e75b9
oit=505ba02552592f23a21960ee8c9caae500086947
mkdir "$tmp/src"
git archive HEAD | tar -xf - -C "$tmp/src"
git archive "$d" cmd/zagent/main.go internal/management tests/management/{employee.sh,testdata/employee.go} tests/oit/abprobe | tar -xf - -C "$tmp/src"
git clone -q --no-local --no-checkout "${OIT_SRC:-../oit-go}" "$tmp/oit"
export OIT_SRC="$tmp/oit"
git -C "$OIT_SRC" checkout -q --detach "$oit"
cd "$tmp/src"
cp tests/oit/testdata/employee_test.go internal/management/ab_delivery_test.go
tests/management/employee.sh tests/oit/identity.sh employee-ab
