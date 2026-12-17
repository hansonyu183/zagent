-- Empty isolated KY schema only. Supply @digest from the upstream synthetic reader.
INSERT INTO mup_user (user_id,user_name,state,is_admin,pwd,ask_chg_pwd) VALUES
 ('reader','Reader','A','N',@digest,'N'),('denied','Denied','A','N',@digest,'N');
INSERT INTO mup_user_role (user_id,role_id) VALUES ('reader','buyer');
INSERT INTO mup_role_priv (role_id,priv_obj_id,actions) VALUES ('buyer','v_ab','A');
INSERT INTO mup_modu (modu_id) VALUES ('sup');
INSERT INTO mup_modu_obj (modu_id,obj_id) VALUES ('sup','v_ab');
INSERT INTO mup_priv_obj (obj_id,priv_obj_id) VALUES ('v_ab','v_ab');
INSERT INTO app_voucher_type (voucher_type,voucher_name,obj_id,voucher_group_id,is_vr,stop_flag,check_mode)
 VALUES ('AB','Receipt','v_ab','sup','Y','N','B');
INSERT INTO ebs_vr_ctl (voucher_type) VALUES ('AB');
INSERT INTO ebs_v (voucher_id,voucher_type,voucher_no,voucher_date,state,create_user_id) VALUES
 (11,'AB','AB-11','20260102','A','reader'),
 (12,'AB','AB-12','20260102','A','reader'),
 (13,'AB','AB-13','20260103','A','reader');
INSERT INTO ebs_vr (voucher_id,eba_id,amount) VALUES (11,'S1',14.25),(12,'S2',5),(13,'S1',6);
INSERT INTO ebs_vr_item (voucher_id,item_id,res_id,inp_num,tax_amount) VALUES
 (11,1,'P1',1.25,4.25),(11,2,'P2',2,10),(12,1,'P1',1,5),(13,1,'P2',1,6);
