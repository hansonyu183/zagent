ALTER TABLE isolated.mup_user ADD emp_id text, ADD unit_id text;
INSERT INTO isolated.mup_user(user_id,state,is_admin,user_name)
VALUES ('newcomer','A','N','Newcomer');
CREATE TABLE isolated.app_emp(emp_id text PRIMARY KEY, dept_id text, post_id text, stop_flag text);
CREATE TABLE isolated.mup_user_rela(user_id text, rela_user_id text, rela_type text);
