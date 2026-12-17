-- Extend only #72's synthetic bills. Preserve current balances and permissions.
UPDATE isolated.ebm_bill SET eba_id = CASE
  WHEN bill_id <= 25 THEN 'S1' WHEN bill_id IN (29, 30) THEN 'S3' ELSE 'S2' END;
UPDATE isolated.ebm_bill SET voucher_date='20261217' WHERE bill_id=31;
CREATE TABLE isolated.ebm_io (
  bill_id int, bill_oper_type text, amount numeric, create_voucher_date text
);
-- Through 20261216, retain same-day flows. S3 offsets to zero, and S1
-- distinguishes raw aggregation from adding rounded display values.
INSERT INTO isolated.ebm_io VALUES
  (1,'A',0.006,'20261217'), (2,'A',0.006,'20261217'),
  (26,'B',10,'20261216'), (26,'A',10,'20261217'), (26,'B',2.75,'20261217'),
  (29,'B',10,'20261216'), (29,'B',5,'20261217');
