-- Extend the management ledger for tests/oit/payables.sql.
SET search_path = isolated;
CREATE TABLE mup_user_role (user_id text,role_id text);
CREATE TABLE mup_role_priv (role_id text,priv_obj_id text,actions text);
CREATE TABLE mup_priv_obj_limit (priv_obj_id text);
CREATE TABLE mup_user_limit (user_limit_id int,user_id text,obj_id text,attr_id text);
CREATE TABLE mup_user_limit_val (user_limit_id int,val text);
INSERT INTO mup_user_role VALUES ('worker','buyer');
