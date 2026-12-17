INSERT INTO isolated.mup_modu VALUES ('mup');
INSERT INTO isolated.mup_modu_obj VALUES ('mup_user','mup');
INSERT INTO isolated.mup_priv_obj(obj_id,priv_obj_id) VALUES ('mup_user','mup_user');
ALTER TABLE isolated.mup_user
  ADD can_chg_pwd text, ADD emp_id text, ADD unit_id text,
  ADD frame_id text, ADD frame_can_choose text, ADD note_info text;
INSERT INTO isolated.mup_user(user_id,state,is_admin,user_name)
VALUES ('newcomer','A','N','Newcomer');
