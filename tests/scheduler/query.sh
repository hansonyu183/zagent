#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
scenario=query
tree=HEAD
revision=505ba02552592f23a21960ee8c9caae500086947
. tests/scheduler/oit.sh
cp tests/scheduler/testdata/query.go internal/oit/rated_test.go
cp tests/scheduler/testdata/baseline.go tests/oit/rated.go
tests/oit/identity.sh identity
