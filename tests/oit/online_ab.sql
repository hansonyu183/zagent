-- #45. Append to sample.sql in an empty disposable ledger before startup.
-- Keep the reader's v_ab/A grant and restrict visibility to its own documents.
INSERT INTO mup_user_limit (user_limit_id,user_id,obj_id,attr_id)
 VALUES (1,'reader','v_ab','visible_create_user_id');
INSERT INTO mup_user_limit_val (user_limit_id,val) VALUES (1,'reader');
INSERT INTO ebs_v (voucher_id,voucher_type,voucher_no,voucher_date,state,create_user_id) VALUES
 (20,'AB','AB-20','20260131','A','reader'),
 (21,'AB','AB-21','20260201','A','reader'),
 (22,'AB','AB-22','20260202','A','reader'),
 (23,'AB','AB-23','20260203','B','reader'),
 (24,'AB','AB-24','20260202','A','denied'),
 (25,'AB','AB-25','20260204','A','reader');
INSERT INTO ebs_vr (voucher_id,eba_type,eba_id,amount) VALUES
 (20,'B','S1',1),(21,'B','S1',14.25),(22,'B','S2',5),
 (23,'B','S1',6),(24,'B','S1',8),(25,'B','S1',9);
-- AA identifiers are stored references only. No AA grant or source payload.
INSERT INTO ebs_vr_item (voucher_id,item_id,res_id,inp_num,std_num,tax_amount,total_amount,
 ref_voucher_type,ref_voucher_id,ref_voucher_no,ref_item_id) VALUES
 (20,1,'P1',1,1,1,1,NULL,0,NULL,NULL),
 (21,1,'P1',1.25,2.5,4.25,4.25,'AA',91,'AA-91',7),
 (21,2,'P2',2,2,10,10,'AA',91,'AA-91',8),
 (22,1,'P1',1,1,5,5,NULL,0,NULL,NULL),
 (23,1,'P2',3,3,6,6,NULL,0,NULL,NULL),
 (24,1,'P2',4,4,8,8,NULL,0,NULL,NULL),
 (25,1,'P2',5,5,9,9,NULL,0,NULL,NULL);
