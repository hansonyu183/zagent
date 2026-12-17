#!/usr/bin/env bash
# Combine the pinned collaboration schema and #120 adapter only in the archive.
set -euo pipefail
export ZA52_PORT=39558
source "$(dirname "$0")/../recovery/integration.bash" 5f80bd3f1d96edd01e40ef306f7166a3096a70d6 7c31386c0200c1d895a436dac12e310b9c5b155e
cp tests/recovery/testdata/task.go internal/scheduler/task.go
cp tests/oit/testdata/dispatch.go internal/organization/dispatch_test.go
tests/oit/identity.sh dispatch | tee "$tmp/result"
grep -q '^--- PASS: TestPersonnelDispatch ' "$tmp/result"
