#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
: "${MYSQL_HOME:?path to MySQL 8.0 installation}"
export PATH="$MYSQL_HOME/bin:$PATH"
unset OIT_DELEGATION_DSN OIT_DELEGATION_KEY MYSQL_PWD MYSQL_HOST MYSQL_TCP_PORT
umask 077
tmp=$(mktemp -d /tmp/oit-login.XXXXXXXX)
cleanup() {
  if [[ -f "$tmp/mysql.pid" ]]; then
    mysqladmin --no-defaults --protocol=SOCKET --socket="$tmp/mysql.sock" -uroot shutdown
  fi
  trash "$tmp"
}
trap cleanup EXIT
za=$(cd ../.. && pwd)
OIT_SRC=$(cd "${OIT_SRC:-$za/../oit-go}" && pwd)
export OIT_SRC GOWORK=off
(cd "$OIT_SRC" && go build -o "$tmp/oit" ./cmd/oit)
server=(mysqld --no-defaults --basedir="$MYSQL_HOME" --datadir="$tmp/db" --log-error="$tmp/log")
"${server[@]}" --initialize-insecure
"${server[@]}" --skip-networking --mysqlx=OFF --socket="$tmp/mysql.sock" --pid-file="$tmp/mysql.pid" --daemonize
# Same synthetic users, grants, creator limits and vouchers as --purchase-reads.
{
  sed -e 's/SET search_path = isolated;/USE isolated;/' -e 's/:amount/11.25/g' \
      -e 's/user_id text PRIMARY KEY/user_id varchar(32) PRIMARY KEY/' \
      -e 's/ numeric/ decimal(18,4)/g' "$OIT_SRC"/tests/agent/ledger.sql
  cat <<'SQL'
CREATE TABLE mup_user_bo (user_id text, bo_id text, val text);
CREATE TABLE mup_modu_obj_action (obj_id text, action_id text);
CREATE TABLE sup (sup_id text, service_id text);
INSERT INTO mup_user_role VALUES ('manager','maker');
INSERT INTO mup_role_priv VALUES ('maker','v_ab','ABSTU');
SQL
  cat "$OIT_SRC"/tests/agent/browser-purchase.sql
} | mysql --no-defaults --protocol=SOCKET --socket="$tmp/mysql.sock" -uroot -N
go build -o "$tmp/oit-confirm" ./cmd/oit-confirm
(cd "$za" && GOWORK=off GOPROXY=off go build -tags oit_wait -o "$tmp/" ./cmd/{zagent,zagent-confirm,oit-tools})
(cd "$OIT_SRC" && python3 -I -B "$za/integrations/oit/tests/decision.py" "$tmp")
result=$(mysql --no-defaults --protocol=SOCKET --socket="$tmp/mysql.sock" -uroot -N \
    -e "SELECT @@global.super_read_only,COUNT(*) FROM isolated.ebs_v WHERE voucher_no = 'AB-20260131-001'")
[[ "$result" == $'1\t0' ]]
echo "Business ledger read-only, no AB created"
