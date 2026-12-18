#!/usr/bin/env bash
# Build only the empty MySQL projection. Never import upstream roles or rows.
set -euo pipefail
cd "$(dirname "$0")/../.."
src=${OIT_SRC:-../oit-go}/tests
ZA43_EMPTY_DDL=$(mktemp "${TMPDIR:-/tmp}/za45-ddl.XXXXXXXX")
export ZA43_EMPTY_DDL
trap 'rm "$ZA43_EMPTY_DDL"' EXIT
{
  echo 'CREATE TABLE sup (sup_id text, sup_name text);'
  awk '/^CREATE TABLE |^ALTER TABLE / {ddl=1} ddl {print} /;$/ {ddl=0}' \
    "$src/agent/ledger.sql" "$src/agent/browser-purchase.sql" integrations/oit/tests/firstsend/browser_ab.sql
} | sed -E 's/user_id text PRIMARY KEY/user_id varchar(32) PRIMARY KEY/g
  s/eba_type text DEFAULT/eba_type char(1) DEFAULT/g
  s/(inp_num|std_num) numeric/\1 decimal(18,4)/g
  s/ numeric/ decimal(18,2)/g' >"$ZA43_EMPTY_DDL"
tests/oit/login_catalog.sh freehand
