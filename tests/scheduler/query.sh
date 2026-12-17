#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
scenario=query
tree=HEAD
revision=7c31386c0200c1d895a436dac12e310b9c5b155e
. tests/scheduler/oit.sh
cp tests/scheduler/testdata/query.go internal/oit/rated_test.go
cp tests/scheduler/testdata/baseline.go tests/oit/rated.go
tests/oit/identity.sh identity
