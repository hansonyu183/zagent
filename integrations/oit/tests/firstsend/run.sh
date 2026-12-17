#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d /tmp/oit-firstsend.XXXXXXXX)
unset PGHOSTADDR PGSERVICE PGPORT PGOPTIONS
export PGHOST="$tmp" PGUSER="$(id -un)" PGDATABASE=postgres OIT_TEST_FIRSTSEND_SOCKET="$tmp"
cleanup() {
  if [[ -f "$tmp/db/postmaster.pid" ]]; then pg_ctl -D "$tmp/db" -m fast -w stop; fi
  trash "$tmp"
}
trap cleanup EXIT
za=$(cd ../.. && pwd)
OIT_SRC=$(cd "${OIT_SRC:-$za/../oit-go}" && pwd)
export OIT_SRC GOWORK="$tmp/go.work"
python3 tests/workspace.py "$tmp" "$OIT_SRC" channel
initdb -A trust -D "$tmp/db" --no-locale -E UTF8 >/dev/null
pg_ctl -D "$tmp/db" -o "-k $tmp -h ''" -l "$tmp/pg.log" -w start
psql -Xq -v ON_ERROR_STOP=1 -f firstsend/schema.sql
createdb east
psql -Xq -v ON_ERROR_STOP=1 -d east -v amount=11.25 -f "$OIT_SRC/tests/agent/ledger.sql"
if [[ ${1:-} == --desk ]]; then
  go build -race -o "$tmp/desk" ./cmd/oit-desk
  go build -o "$tmp/employee" ./cmd/employee
  createdb platform
  createdb inbox
  umask 077
  python3 -I -B tests/firstsend/desk.py "$tmp"
  exit
fi
probe() {
  go test -overlay="$tmp/overlay.json" -race -count=1 -run "$1" -v github.com/hansonyu183/oit-go/cmd/oit/httpapi
}
if [[ ${1:-} == --host ]]; then
  OIT_PRESENCE_VECTOR="$PWD/presence/testdata/presence-v1.json" go test -count=1 -run '^TestPresence(Vector|Result)$' -v github.com/hansonyu183/zagent/internal/management
  go build -o "$tmp/zagent-presence" github.com/hansonyu183/zagent/cmd/zagent-presence
  probe '^TestEmployeeHost$'
  exit
fi
psql -Xq -v ON_ERROR_STOP=1 -d east <<'SQL'
ALTER TABLE isolated.mup_priv_obj_limit ADD op text, ADD limit_val text, ADD user_attr_id text, ADD obj_attr_id text;
INSERT INTO isolated.rep_ds VALUES ('ds_012','Payable detail');
INSERT INTO isolated.mup_modu VALUES ('rep_ds');
INSERT INTO isolated.mup_modu_obj VALUES ('ds_ds_012','rep_ds');
INSERT INTO isolated.mup_priv_obj VALUES ('ds_ds_012','ds_ds_012','Payable detail');
INSERT INTO isolated.mup_role_priv VALUES ('buyer','rep_ds','E'),('buyer','ds_ds_012','A'),('buyer','ebm_rep.pay','A');
SET search_path = isolated;
CREATE TABLE sup (sup_id text, sup_name text, service_id text, owe_time_limit int);
CREATE TABLE sup_service (service_id text, parent_service_id text);
CREATE TABLE ebm_bill (bill_id int, bill_type text, eba_id text, ebm_brand_id text, dept_id text,
 emp_id text, project_id text, state text, note_info text, voucher_id int, voucher_type text,
 voucher_no text, voucher_date text, date_lmt_ebm text, amount numeric, finish_amount numeric);
INSERT INTO sup VALUES ('S1','One','01',1),('S2','Two','01',1);
INSERT INTO ebm_bill (bill_id,bill_type,eba_id,state,voucher_date,amount,finish_amount) VALUES
 (1,'C','S1','A','20260130',1250,250),(2,'C','S1','A','20260131',500,0),(3,'C','S2','A','20260130',300,0);
INSERT INTO isolated.ebs_v VALUES (4,'AB-2','AB','20260102','A','manager');
INSERT INTO isolated.ebs_vr VALUES (4,'S2','W','CNY',15);
SQL
psql -Xq -v ON_ERROR_STOP=1 -d east -f tests/firstsend/browser_ab.sql
createdb -T east revoked
psql -Xq -v ON_ERROR_STOP=1 -d revoked -c "DELETE FROM isolated.mup_role_priv WHERE role_id='buyer' AND priv_obj_id='v_ab'"
createdb -T east limited
psql -Xq -v ON_ERROR_STOP=1 -d limited -c "INSERT INTO isolated.mup_user_limit VALUES (1,'worker','v_ab','visible_create_user_id'),(4,'worker','ebm_rep.pay','eba_id'); INSERT INTO isolated.mup_user_limit_val VALUES (1,'manager')"
for pass in initial retry; do
  OIT_FIRSTSEND_PASS="$pass" probe '^Test(FirstSend|EmployeePresence|PayableFilterSource)$'
  psql -XAt -v ON_ERROR_STOP=1 -c 'SELECT * FROM oit_channel.first_send ORDER BY ledger,client_request_id' > "$tmp/$pass"
  if [[ "$pass" == initial ]]; then pg_ctl -D "$tmp/db" -l "$tmp/pg.log" -w restart; fi
done
test "$(wc -l < "$tmp/initial")" -eq 8
cmp "$tmp/initial" "$tmp/retry"
