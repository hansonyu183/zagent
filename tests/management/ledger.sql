-- Minimal synthetic ledger for the real oit-go session endpoints.
CREATE SCHEMA isolated;
SET search_path = isolated;
CREATE TABLE mup_priv_obj (obj_id text, priv_obj_id text, obj_name text);
CREATE TABLE mup_modu_obj (obj_id text, modu_id text);
CREATE TABLE mup_modu (modu_id text);
CREATE TABLE rep_ds (ds_id text, name text);
CREATE TABLE app_para (para_id text, para_value text);
CREATE TABLE mup_user (user_id text PRIMARY KEY, state text, is_admin text,
                       pwd text, user_name text, ask_chg_pwd text);
-- Synthetic worker from oit-go's TestNativeAuthentication.
INSERT INTO mup_user VALUES
('worker','A','N','999A5E2ACCC63C3C28EE1216C4B83CCB','Worker','N'),
('manager','A','N','999A5E2ACCC63C3C28EE1216C4B83CCB','Manager','N');
CREATE TABLE app_voucher_type (
  voucher_type text, voucher_name text, obj_id text, is_vr text, stop_flag text, check_mode
  text, head_mask text, time_mask text, id_len text, sep_char text,
  allow_create_check_same_user text, show_sub_type text, voucher_group_id text,
  oa_request_type text);
CREATE TABLE ebs_vr_ctl (
  voucher_type text, allow_main_grid_input text, bo_lmt_eba_id text, bo_lmt_ebm_brand_id
  text, bo_lmt_edt_id text, bo_lmt_emf_shop text, bo_lmt_mio_account text, bo_lmt_sup_id
  text, eba_res_oper_flag text, ebm_pre_oper_flag text, ebm_should_oper_flag text,
  is_tax_price text, item_amount_round_flag text, item_lmt_in_ceil_price text,
  item_lmt_out_floor_price text, item_res_cost_opt text, item_res_edt_eba_oper_flag text,
  item_res_edt_flag text, item_res_edt_oper_flag text, item_res_vir_edt_oper_flag text,
  item_res_vir_finish_to_clear text, item_sync_price_flag text, main_res_edt_flag text,
  main_res_edt_oper_flag text, main_res_vir_edt_oper_flag text, main_res_vir_finish_to_clear
  text, mem_card_support text, mio_oper_flag text, mio_subject_id text, price_type text,
  tax_rate text, price_ref_eba_group text, price_ref_sup text, price_ref_user_bind text,
  price_ref_last_eba_price text);
CREATE TABLE ebs_vr_ref_set (
  voucher_type text, ref_voucher_type text, mix_id text, allow_flag text, allow_ref_finished
  text, res_opt text, num_opt text, num_convert_opt text, once_flag text, can_exceed_flag
  text, date_offset text, eba_opt text, edt_opt text, emf_shop_opt text, finish_flag text,
  finish_to_clear_vir_edt text, main_ref_mode text, price_opt text, sup_opt text);
