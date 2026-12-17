#!/usr/bin/env bash
# Combine the pinned collaboration schema and #120 adapter only in the archive.
set -euo pipefail
export ZA52_PORT=39558
source "$(dirname "$0")/../recovery/integration.bash" 5f80bd3f1d96edd01e40ef306f7166a3096a70d6 505ba02552592f23a21960ee8c9caae500086947
cp tests/recovery/testdata/task.go internal/scheduler/task.go
cp tests/oit/testdata/dispatch.go internal/organization/dispatch_test.go
tests/oit/identity.sh dispatch | tee "$tmp/result"
grep -q '^--- PASS: TestPersonnelDispatch ' "$tmp/result"
