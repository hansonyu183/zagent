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
\ir ../management/directory.sql
INSERT INTO mup_user(user_id,state,is_admin,pwd,user_name,ask_chg_pwd)
 SELECT 'directory','A','Y',pwd,'Directory','N' FROM mup_user WHERE user_id='worker';
UPDATE mup_user SET unit_id='unit',emp_id='E1' WHERE user_id='finance';
