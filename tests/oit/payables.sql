-- #254 firstsend sample on the disposable east ledger, with real browser sign-in.
SET search_path=isolated;
CREATE TABLE mup_user_para (user_id text, para_id text, para_value text);
ALTER TABLE isolated.mup_priv_obj_limit ADD op text, ADD limit_val text, ADD user_attr_id text, ADD obj_attr_id text;
INSERT INTO isolated.rep_ds VALUES ('ds_012','Payable detail');
INSERT INTO isolated.mup_modu VALUES ('rep_ds');
INSERT INTO isolated.mup_modu_obj VALUES ('ds_ds_012','rep_ds');
INSERT INTO isolated.mup_priv_obj VALUES ('ds_ds_012','ds_ds_012','Payable detail');
INSERT INTO isolated.mup_role_priv VALUES ('buyer','rep_ds','E'),('buyer','ds_ds_012','A'),('buyer','ebm_rep.pay','A');
CREATE TABLE sup (sup_id text, sup_name text, service_id text, owe_time_limit int);
CREATE TABLE sup_service (service_id text, parent_service_id text);
CREATE TABLE ebm_bill (bill_id int, bill_type text, eba_id text, ebm_brand_id text, dept_id text,
 emp_id text, project_id text, state text, note_info text, voucher_id int, voucher_type text,
 voucher_no text, voucher_date text, date_lmt_ebm text, amount numeric, finish_amount numeric);
INSERT INTO sup VALUES ('S1','One','01',1),('S2','Two','01',1);
INSERT INTO ebm_bill (bill_id,bill_type,eba_id,state,voucher_date,amount,finish_amount) VALUES
 (1,'C','S1','A','20260130',1250,250),(2,'C','S1','A','20260131',500,0),(3,'C','S2','A','20260130',300,0);
