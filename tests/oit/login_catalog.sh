#!/usr/bin/env bash
# Use #35 empty DDL or the #258 synthetic login sample. Neither database accepts network connections.
set -euo pipefail
cd "$(dirname "$0")/../.."
: "${MYSQL_HOME:?isolated MySQL installation}"
umask 077
tmp=$(mktemp -d "${TMPDIR:-/tmp}/za43-login.XXXXXXXX")
export PATH="$MYSQL_HOME/bin:$PATH" PGHOST="$tmp" ZA43_LOGIN="$tmp/mysql.sock"
unset PGSERVICE PGHOSTADDR PGPORT PGUSER PGDATABASE
cleanup() {
  if [[ -f "$tmp/my.pid" ]]; then mysqladmin --no-defaults -uroot --socket="$ZA43_LOGIN" shutdown; fi
  if [[ -f "$tmp/pg/postmaster.pid" ]]; then pg_ctl -D "$tmp/pg" -m fast stop; fi
  rm -r "$tmp"
}
trap cleanup EXIT
initdb -D "$tmp/pg" --no-locale -E UTF8 -A trust >"$tmp/init"
pg_ctl -D "$tmp/pg" -l "$tmp/postgres.log" -o "-k $tmp -h ''" start
server=(mysqld --no-defaults --basedir="$MYSQL_HOME" --datadir="$tmp/data" --log-error="$tmp/mysql.log")
"${server[@]}" --initialize-insecure
"${server[@]}" --socket="$ZA43_LOGIN" --pid-file="$tmp/my.pid" --skip-networking --loose-mysqlx=OFF --daemonize
db=(mysql --no-defaults -uroot --socket="$ZA43_LOGIN" -N)
if [[ ${1:-} == agent ]]; then
  src=${OIT_SRC:-../oit-go}/tests/agent
  # Use the upstream read-only fixture. Leave the disposable owner able to
  # revoke the synthetic role. The HTTP process has SELECT only.
  {
    sed -e 's/SET search_path = isolated;/USE isolated;/' -e 's/:amount/11.25/g' \
        -e 's/user_id text PRIMARY KEY/user_id varchar(32) PRIMARY KEY/' \
        -e 's/ numeric/ decimal(18,4)/g' "$src/ledger.sql"
    sed '/^SET GLOBAL/,$d' "$src/browser-purchase.sql"
    echo "CREATE USER 'probe'@'localhost' IDENTIFIED BY 'localonly'; GRANT SELECT ON isolated.* TO 'probe'@'localhost';"
  } | "${db[@]}"
  tests/oit/identity.sh agent
  exit
fi
: "${ZA43_EMPTY_DDL:?trusted empty #35 tables only}"
"${db[@]}" -e 'CREATE DATABASE za35 CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci'
"${db[@]}" za35 <"$ZA43_EMPTY_DDL"
{
  echo "SET @digest='999A5E2ACCC63C3C28EE1216C4B83CCB';"
  cat tests/oit/sample.sql
  cat tests/oit/online_ab.sql
  echo "INSERT INTO app_grid_fmt_def(fmt_id,col_id,visible) VALUES('voucher_grid_def_AB','res_id','1');"
  echo "CREATE USER 'probe'@'localhost' IDENTIFIED BY 'localonly'; GRANT SELECT ON za35.* TO 'probe'@'localhost';"
} | "${db[@]}" za35
[[ $("${db[@]}" za35 -e "SELECT CONCAT(m.modu_id,'/',p.priv_obj_id,':',v.voucher_type,':',r.user_id,':',g.actions)
 FROM mup_modu_obj m JOIN mup_priv_obj p USING(obj_id) JOIN app_voucher_type v ON v.obj_id=p.priv_obj_id
 JOIN mup_role_priv g USING(priv_obj_id) JOIN mup_user_role r USING(role_id)") == sup/v_ab:AB:reader:A ]]
if [[ ${1:-} == freehand ]]; then
  export ZA35_MY_CNF="$tmp/probe.cnf"
  printf '[client]\nuser=probe\npassword=localonly\nsocket=%s\n' "$ZA43_LOGIN" >"$ZA35_MY_CNF"
fi
tests/oit/identity.sh login "${1:-}"
