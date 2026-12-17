-- Extend the #37 synthetic ledger for native AB reads.
\ir ../management/ledger.sql
CREATE TABLE mup_user_role (user_id text,role_id text);
CREATE TABLE mup_role_priv (role_id text,priv_obj_id text,actions text);
CREATE TABLE mup_priv_obj_limit (priv_obj_id text);
CREATE TABLE mup_user_limit (user_limit_id int,user_id text,obj_id text,attr_id text);
CREATE TABLE mup_user_limit_val (user_limit_id int,val text);
CREATE TABLE ebs_v (voucher_id int,voucher_no text,voucher_type text,voucher_date text,state text,create_user_id text);
CREATE TABLE ebs_vr (voucher_id int,eba_id text,edt_id text,money_type text,amount numeric);
CREATE TABLE ebs_vr_item (voucher_id int,item_id int,res_id text,inp_num numeric,inp_unit_type_id text,
 tax_price numeric,tax_amount numeric,ref_voucher_id int,ref_item_id int);
INSERT INTO mup_user_role VALUES ('worker','buyer');
INSERT INTO mup_role_priv VALUES ('buyer','v_ab','A');
INSERT INTO mup_modu VALUES ('sup');
INSERT INTO mup_modu_obj VALUES ('v_ab','sup');
INSERT INTO mup_priv_obj VALUES ('v_ab','v_ab','Receipt');
INSERT INTO app_voucher_type (voucher_type,voucher_name,obj_id,is_vr,stop_flag) VALUES ('AB','Receipt','v_ab','Y','N');
INSERT INTO ebs_v VALUES (1,'AB-1','AB','20260102','A','worker');
INSERT INTO ebs_vr VALUES (1,'S1','W','CNY',:amount);
INSERT INTO ebs_vr_item VALUES (1,1,'P1',1,'U',:amount,:amount,NULL,NULL);
