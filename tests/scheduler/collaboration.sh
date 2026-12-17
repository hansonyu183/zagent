#!/usr/bin/env bash
# Use the existing isolated OIT ledger, real collaboration fixture and #52 task adapter.
set -euo pipefail
cd "$(dirname "$0")/../.."
scenario=collaboration
export ZA55_MODE=${1:-restart}
[[ $ZA55_MODE == restart || $ZA55_MODE == delivery ]]
tree=$(git merge-tree --write-tree HEAD f0be2ce0de19797f5d59e1f02ebdd3dbdda62008)
revision=7c31386c0200c1d895a436dac12e310b9c5b155e
. tests/scheduler/oit.sh
cp tests/recovery/testdata/task.go internal/scheduler/
cp tests/scheduler/testdata/collaboration.go internal/collaboration/restart_test.go
sed -e 's/export ZA39_PORT=39551/export ZA39_PORT="$ZA55_PORT"/' \
    -e '/^go test -race/c\
go build -tags collaboration -o "$ZA39_BIN/" ./cmd/zagent ./cmd/zagent-scheduler\
go test -tags collaboration -race -count=1 -run "^TestCollaborationReplay$" -v ./internal/collaboration' \
    -e 's/JOIN collaboration_current_tasks t/JOIN collaboration_tasks t/' \
    tests/management/collaboration.sh > tests/management/restart.sh
bash tests/management/restart.sh | tee "$tmp/result"
grep -q '^--- PASS: TestCollaborationReplay ' "$tmp/result"
