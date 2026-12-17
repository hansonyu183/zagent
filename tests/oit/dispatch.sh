#!/usr/bin/env bash
# Disposable combination only. Never expose the test transaction hook in a host binary.
set -euo pipefail
export ZA52_PORT=39558
source "$(dirname "$0")/../recovery/integration.bash" e293ccd70a4298d515257c0bfe58afe54ac45ecc 7c31386c0200c1d895a436dac12e310b9c5b155e
cp tests/recovery/testdata/task.go internal/scheduler/task.go
cat > internal/scheduler/export_test.go <<'GO'
package scheduler

var SignalInTest = signal
GO
cp tests/oit/testdata/dispatch.go internal/scheduler/dispatch_test.go
tests/oit/identity.sh dispatch | tee "$tmp/result"
grep -q '^--- PASS: TestPersonnelDispatch ' "$tmp/result"
