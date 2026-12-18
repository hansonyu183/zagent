#!/usr/bin/env bash
# Never use a caller-provided cluster, socket or ledger.
set -euo pipefail
cd "$(dirname "$0")"
tmp=$(mktemp -d /tmp/za45-aa.XXXXXXXX)
cleanup() {
  if [[ -f "$tmp/db/postmaster.pid" ]]; then pg_ctl -D "$tmp/db" -m fast stop; fi
  rm -r "$tmp"
}
trap cleanup EXIT
initdb -D "$tmp/db" --no-locale -E UTF8 -A trust >"$tmp/init"
pg_ctl -D "$tmp/db" -l "$tmp/log" -o "-k $tmp -h ''" start
db=(env -i PATH="$PATH" PGHOST="$tmp" PGDATABASE=postgres psql -XqAt -v ON_ERROR_STOP=1)
"${db[@]}" -1 -f receipt_baseline.sql
"${db[@]}" >"$tmp/actual" <<'SQL'
BEGIN READ ONLY;
SET LOCAL search_path=isolated;
SELECT v.voucher_id,v.voucher_no,i.item_id,v.state,h.eba_id,h.edt_id,i.res_id,i.inp_unit_type_id,
 i.std_num,i.inp_amount,i.tax_amount,i.total_amount
FROM ebs_v v JOIN ebs_vr h USING(voucher_id) JOIN ebs_vr_item i USING(voucher_id)
JOIN sup s ON s.sup_id=h.eba_id JOIN edt w USING(edt_id) JOIN res p USING(res_id)
JOIN ebs_vr_ref_set r ON r.ref_voucher_type=v.voucher_type
JOIN app_voucher_type t ON t.voucher_type=r.voucher_type
JOIN ebs_vr_ctl c ON c.voucher_type=t.voucher_type
WHERE c.tax_rate='13' AND c.is_tax_price='Y' AND c.item_res_edt_oper_flag='+'
 AND c.ebm_should_oper_flag='+' AND c.eba_res_oper_flag='+'
 AND v.voucher_type='AA' AND v.state='B' AND t.voucher_type='AB' AND t.check_mode='B'
 AND (SELECT count(*) FROM ebs_vr_item WHERE voucher_id=v.voucher_id)=1
 AND r.allow_flag='Y' AND r.can_exceed_flag='N' AND s.state='A' AND w.stop_flag='N'
 AND p.stop_flag='N' AND p.edt_io_flag='Y' AND h.eba_type='B' AND i.is_main='N'
 AND i.std_unit_type_id=i.inp_unit_type_id AND i.inp_num_factor='1'
 AND i.inp_num=i.std_num AND i.ass_num=0 AND i.tax_rate=13
 AND i.inp_price*i.inp_num=i.inp_amount AND i.tax_price*i.inp_num=i.total_amount
 AND i.inp_amount+i.tax_amount=i.total_amount AND i.total_amount=h.amount
 AND NOT EXISTS (SELECT FROM ebs_vr_ref_finish WHERE ref_voucher_id=v.voucher_id AND voucher_type=r.mix_id);
SELECT edt_id,res_id,num,ass_num FROM edt_res
 WHERE (sub_attr_val_1,sub_attr_val_2,sub_attr_val_3,batch_no,edt_site_id)=('-','-','-','-','-');
SELECT s.sup_id,s.should_out,s.pre_out,b.bill_id,b.bill_type,b.voucher_type,b.voucher_id,
 b.amount,b.finish_amount,b.amount-b.finish_amount
 FROM sup s JOIN ebm_bill b ON b.eba_id=s.sup_id;
SELECT voucher_type,voucher_id,item_id,bill_id,eba_id,bill_type,bill_oper_type,amount
 FROM ebm_io WHERE voucher_type IS DISTINCT FROM 'AB' ORDER BY voucher_id,item_id;
-- Recompute by supplier, independently of the bill projection. The second
-- case replays 9898fe1's empty input without deleting any fixture rows.
WITH flows AS (
 SELECT eba_id,bill_type,CASE bill_oper_type WHEN 'A' THEN amount WHEN 'B' THEN -amount END AS delta
 FROM ebm_io
), balances AS (
 SELECT sample,s.should_out,s.pre_out,
  COALESCE(sum(delta) FILTER (WHERE i.bill_type='C'),0) AS payable,
  COALESCE(sum(delta) FILTER (WHERE i.bill_type='D'),0) AS advance
 FROM sup s CROSS JOIN (VALUES ('baseline',true),('empty',false)) cases(sample,include_flows)
 LEFT JOIN flows i ON include_flows AND i.eba_id=s.sup_id
 GROUP BY sample,s.sup_id
)
SELECT sample,payable,advance,payable=should_out AND advance=pre_out FROM balances ORDER BY sample;
SELECT (SELECT count(*) FROM ebs_vr_item WHERE ref_voucher_id=91),
 (SELECT count(*) FROM ebs_v WHERE voucher_type='AB'),
 (SELECT count(*) FROM edt_io),(SELECT count(*) FROM edt_io_vir),(SELECT count(*) FROM sup_io),
 (SELECT count(*) FROM ebm_io WHERE voucher_type='AB'),(SELECT count(*) FROM ebs_v_log),(SELECT count(*) FROM ebs_v_oper_log);
COMMIT;
SQL
diff -u - "$tmp/actual" <<'EXPECTED'
91|AA-91|1|B|S1|W|P1|U|10.0000|1000.00|130.00|1130.00
W|P1|12.5000|0
S1|40.00|0.00|1|C|DX|81|50.00|10.00|40.00
DX|81|1|1|S1|C|A|50.00
DB|82|2|1|S1|C|B|10.00
baseline|40.00|0|t
empty|0|0|f
0|0|0|0|0|0|0|0
EXPECTED
cat "$tmp/actual"
