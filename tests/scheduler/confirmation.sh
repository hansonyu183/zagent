#!/usr/bin/env bash
# Run from the #90 candidate. Integrate D's draft only in the disposable archive.
set -euo pipefail
cd "$(dirname "$0")/../.."
scenario=confirmation
tree=$(git merge-tree --write-tree HEAD a930410f9c5bbf574eda5ea94466537cbf270d4a)
revision=505ba02552592f23a21960ee8c9caae500086947
. tests/scheduler/oit.sh
# As in employee_recovery.sh, preserve the employee decision and one-shot delivery checks.
cp tests/oit/testdata/employee_test.go internal/management/ab_delivery_test.go
cp tests/scheduler/testdata/confirmation.go internal/oit/platform_restart_test.go
tests/management/employee.sh tests/oit/identity.sh employee-ab
