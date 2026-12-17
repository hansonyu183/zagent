-- One disposable PostgreSQL database only. Selected KY columns for measurement,
-- not a schema for running the posting service. No AB or approval events.
\ir ../management/ledger.sql

-- Definitions only. No role assignments or action grants.
INSERT INTO mup_priv_obj VALUES ('v_aa','v_aa','Order'),('v_ab','v_ab','Receipt');
INSERT INTO app_voucher_type(voucher_type,voucher_name,obj_id,is_vr,stop_flag,check_mode)
VALUES ('AA','Order','v_aa','Y','N','B'), ('AB','Receipt','v_ab','Y','N','B');
INSERT INTO ebs_vr_ctl(voucher_type,allow_main_grid_input,bo_lmt_eba_id,bo_lmt_ebm_brand_id,
 bo_lmt_edt_id,bo_lmt_emf_shop,bo_lmt_mio_account,bo_lmt_sup_id,eba_res_oper_flag,
 ebm_pre_oper_flag,ebm_should_oper_flag,is_tax_price,item_amount_round_flag,
 item_lmt_in_ceil_price,item_lmt_out_floor_price,item_res_cost_opt,item_res_edt_eba_oper_flag,
 item_res_edt_flag,item_res_edt_oper_flag,item_res_vir_edt_oper_flag,item_sync_price_flag,
 main_res_edt_flag,main_res_edt_oper_flag,main_res_vir_edt_oper_flag,mem_card_support,
 mio_oper_flag,price_type,tax_rate,price_ref_eba_group,price_ref_sup,price_ref_user_bind,price_ref_last_eba_price)
VALUES ('AB','N','N','N','N','N','N','Y','+','~','+','Y','N','N','N','B','~','A','+','~','N',
 'A','~','~','N','~','A','13','N','N','N','N');
INSERT INTO ebs_vr_ref_set(voucher_type,ref_voucher_type,mix_id,allow_flag,allow_ref_finished,
 res_opt,num_opt,num_convert_opt,once_flag,can_exceed_flag,date_offset,eba_opt,edt_opt,emf_shop_opt,
 finish_flag,finish_to_clear_vir_edt,main_ref_mode,price_opt,sup_opt)
VALUES ('AB','AA','AB','Y','N','A','A','~','N','N','-1','~','~','~','Y','N','A','A','A');

CREATE TABLE sup(sup_id text PRIMARY KEY,state text,should_out numeric(14,2),pre_out numeric(14,2));
CREATE TABLE edt(edt_id text PRIMARY KEY,stop_flag text);
CREATE TABLE res(res_id text PRIMARY KEY,stop_flag text,edt_io_flag text);
INSERT INTO sup VALUES ('S1','A',40,0);
INSERT INTO edt VALUES ('W','N');
INSERT INTO res VALUES ('P1','N','Y');

CREATE TABLE ebs_v(voucher_id int PRIMARY KEY,voucher_type text,voucher_no text,
 voucher_date text,state text,create_user_id text);
CREATE TABLE ebs_vr(voucher_id int PRIMARY KEY,eba_type text,eba_id text,edt_id text,
 money_type text,money_factor numeric,discount numeric,amount numeric(14,2),
 io_amount numeric,pre_amount numeric,should_amount numeric);
CREATE TABLE ebs_vr_item(voucher_id int,item_id int,is_main text,main_id int,res_id text,
 inp_unit_type_id text,std_unit_type_id text,inp_num_factor text,inp_num numeric(12,4),
 std_num numeric(12,4),ass_num numeric,discount numeric,tax_rate numeric,
 inp_price numeric,tax_price numeric,tag_price numeric,discount_price numeric,
 inp_amount numeric(14,2),tax_amount numeric(14,2),total_amount numeric(14,2),
 item_fee_1 numeric,item_fee_2 numeric,ref_voucher_id int,ref_item_id int,
 PRIMARY KEY(voucher_id,item_id));
CREATE TABLE ebs_vr_ref_finish(voucher_type text,ref_voucher_id int);
INSERT INTO ebs_v VALUES (91,'AA','AA-91','20260131','B','worker');
INSERT INTO ebs_vr VALUES (91,'B','S1','W','A',1,100,1130,0,0,0);
INSERT INTO ebs_vr_item VALUES
 (91,1,'N',1,'P1','U','U','1',10,10,0,100,13,100,113,100,100,1000,130,1130,0,0,0,0);

CREATE TABLE edt_res(res_id text,edt_id text,sub_attr_val_1 text,sub_attr_val_2 text,
 sub_attr_val_3 text,batch_no text,edt_site_id text,num numeric(14,4),ass_num numeric);
INSERT INTO edt_res VALUES ('P1','W','-','-','-','-','-',12.5,0);
CREATE TABLE edt_io(voucher_id int,item_id int,edt_id text,res_id text,std_num numeric);
CREATE TABLE edt_io_vir(voucher_id int,is_main text);
CREATE TABLE sup_io(voucher_id int,item_id int,sup_id text,res_id text,std_num numeric,total_amount numeric);
-- Opening projection only: DX creation and the C leg of a prior DB settlement.
-- Neither source is the AA order or the AB to be tested.
CREATE TABLE ebm_bill(bill_id int PRIMARY KEY,bill_type text,eba_id text,voucher_id int,
 amount numeric(14,2),finish_amount numeric(14,2),voucher_type text);
INSERT INTO ebm_bill VALUES (1,'C','S1',81,50,10,'DX');
CREATE TABLE ebm_io(voucher_id int,item_id int,bill_id int,bill_type text,bill_oper_type text,
 amount numeric(14,2),eba_id text,voucher_type text,PRIMARY KEY(voucher_id,item_id));
INSERT INTO ebm_io VALUES
 (81,1,1,'C','A',50,'S1','DX'),
 (82,2,1,'C','B',10,'S1','DB');
CREATE TABLE ebs_v_oper_log(rec_id int PRIMARY KEY,voucher_id int,voucher_type text,voucher_no text,
 oper_date text,oper_time text,oper_user_id text,oper_type text);
CREATE TABLE ebs_v_log(voucher_id int,voucher_type text,voucher_no text,state text);
