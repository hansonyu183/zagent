-- Read-only browser AB projection on top of the disposable first-send ledger.
SET search_path = isolated;
INSERT INTO ebs_v VALUES (5,'AB-3','AB','20260103','A','manager');
ALTER TABLE ebs_v ADD dept_id text, ADD emp_id text, ADD note_info text, ADD voucher_sub_type text,
 ADD create_date text, ADD check_user_id text, ADD check_date text;
ALTER TABLE ebs_vr ADD edt_site_id text, ADD target_edt_id text, ADD eba_type text DEFAULT 'B',
 ADD money_factor numeric, ADD discount numeric, ADD discount_amount numeric, ADD date_lmt_ebm text,
 ADD date_lmt_res text, ADD ass_no text, ADD ebm_brand_id text, ADD project_id text, ADD ref_type text,
 ADD mio_account text, ADD mio_method_id text, ADD io_amount numeric, ADD pre_amount numeric,
 ADD should_amount numeric, ADD vir_edt_oper_flag text, ADD emf_shop_id text, ADD emf_center_id text,
 ADD emf_process_id text, ADD emf_v_no text;
ALTER TABLE ebs_vr_item ADD main_id int, ADD inp_price numeric, ADD tag_price numeric, ADD discount_price numeric,
 ADD inp_amount numeric, ADD tag_amount numeric, ADD discount_amount numeric, ADD total_amount numeric,
 ADD discount numeric, ADD tax_rate numeric, ADD item_fee_1 numeric, ADD item_fee_2 numeric, ADD cost_price numeric,
 ADD note_info text, ADD state text, ADD batch_no text, ADD produce_date text, ADD item_date_lmt text,
 ADD ref_voucher_no text, ADD ref_voucher_type text, ADD item_edt_id text, ADD item_edt_site_id text,
 ADD sub_attr_val_1 text, ADD sub_attr_val_2 text, ADD sub_attr_val_3 text;
ALTER TABLE sup ADD state text;
CREATE TABLE app_dict_def (dict_id text, code text, name text, order_id int);
CREATE TABLE res (res_id text, res_name text, res_model text, res_spec text, bar_code text,
 ext_1 text, ext_2 text, ext_4 text, ext_5 text);
CREATE TABLE edt_res (res_id text, edt_id text, edt_site_id text, sub_attr_val_1 text, sub_attr_val_2 text,
 sub_attr_val_3 text, batch_no text, num numeric, ass_num numeric);
CREATE TABLE edt (edt_id text, edt_name text, stop_flag text);
CREATE TABLE ebs_vr_item_attr (voucher_id int, item_id int, attr_id text, attr_val text);
