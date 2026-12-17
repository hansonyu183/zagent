SET search_path=isolated;
CREATE TABLE mup_user_para(user_id text,para_id text,para_value text);
-- Two non-admin operators. Only the first overdue bill is visible to both.
INSERT INTO mup_user(user_id,state,is_admin,pwd,user_name,ask_chg_pwd)
 SELECT name,'A','N',pwd,name,'N' FROM mup_user CROSS JOIN (VALUES ('watch'),('finance')) AS t(name)
 WHERE user_id='worker';
INSERT INTO mup_modu VALUES ('ebm');
INSERT INTO mup_modu_obj VALUES ('ebm_rep.pay','ebm');
INSERT INTO mup_priv_obj VALUES ('ebm_rep.pay','ebm_rep.pay','Payables');
INSERT INTO mup_user_role VALUES ('watch','monitor'),('finance','finance');
INSERT INTO mup_role_priv VALUES ('monitor','ebm_rep.pay','A'),('finance','ebm_rep.pay','A');
ALTER TABLE mup_priv_obj_limit ADD op text, ADD limit_val text, ADD user_attr_id text, ADD obj_attr_id text;
CREATE TABLE mup_user_attr(user_id text, attr_id text, attr_val text);
INSERT INTO mup_priv_obj_limit VALUES ('ebm_rep.pay','A','dept_id','dept',NULL);
INSERT INTO mup_user_attr VALUES ('watch','dept','A'),('finance','dept','B');
CREATE TABLE ebm_bill(bill_id int PRIMARY KEY,bill_type text,eba_id text,ebm_brand_id text,
 dept_id text,emp_id text,project_id text,state text,note_info text,voucher_id int,voucher_type text,
 voucher_no text,voucher_date text,date_lmt_ebm text,amount numeric,finish_amount numeric);
INSERT INTO ebm_bill(bill_id,bill_type,dept_id,date_lmt_ebm,amount,finish_amount,voucher_date)
 SELECT n,'C','A,B','20261217',50,0,'20261101' FROM generate_series(1,25) n;
INSERT INTO ebm_bill(bill_id,bill_type,dept_id,date_lmt_ebm,amount,finish_amount,voucher_date) VALUES
 (26,'C','A,B','20261216',50,12.75,'20261101'),
 (27,'C','A','20261216',10,0,'20261101'),
 (28,'C','B','20261216',20,0,'20261101'),
 (29,'C','A,B','20261216',15,15,'20261101'),
 (30,'C','A,B','20261216',15,20,'20261101'),
 (31,'C','A,B',NULL,20,0,'20261101');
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
