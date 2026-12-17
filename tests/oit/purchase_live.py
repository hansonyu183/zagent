"""Run from ZAgent with the pinned oit-go checkout and a local MySQL 8 distribution."""
import json
import os
from pathlib import Path
import re
import subprocess as sp
import sys
import tempfile
import time

root = Path(__file__).resolve().parents[2]
src = Path(os.environ["OIT_SRC"]).resolve()
mysql = Path(os.environ["MYSQL_HOME"]).resolve()
if (sp.check_output(["git", "-C", src, "rev-parse", "HEAD"], text=True).strip()
        != "81dfb7e217c4c995bd3a54f3db633ba1a2d4c268"
        or sp.check_output(["git", "-C", src, "status", "--porcelain"])):
    raise SystemExit("expected clean oit-go #268")
sys.path.insert(0, str(src / "tests/receipt"))
import run as fixture


def load(tmp, env):
    # The upstream fixture builds its native schema in PostgreSQL. Transfer
    # only this fresh synthetic schema and its original workflow roles.
    def pg(*args):
        return sp.check_output(["psql", "-XqAt", "-v", "ON_ERROR_STOP=1", *args], env=env, text=True)

    pg("-1", "-f", tmp / "oit/receipt_baseline.sql", "-f", tmp / "ddl.sql",
       "-f", fixture.HERE / "fixture.sql", "-f", fixture.HERE / "workflow.sql")
    ddl = pg("-c", """
      SELECT 'CREATE TABLE '||table_name||' ('||
        string_agg(column_name||' '|| CASE data_type
          WHEN 'character varying' THEN 'varchar('||character_maximum_length||')'
          WHEN 'character' THEN 'char('||character_maximum_length||')'
          WHEN 'numeric' THEN 'decimal('||numeric_precision||','||numeric_scale||')'
          ELSE data_type END,',' ORDER BY ordinal_position)||');'
      FROM information_schema.columns WHERE table_schema='receipt' GROUP BY table_name;
      SELECT 'ALTER TABLE '||tablename||' ADD '||
        CASE WHEN indexdef LIKE 'CREATE UNIQUE%' THEN 'UNIQUE ' ELSE 'INDEX ' END||
        substr(indexdef,strpos(indexdef,'('))||';'
      FROM pg_indexes WHERE schemaname='receipt';""")
    data = sp.check_output(["pg_dump", "--data-only", "--inserts", "-n", "receipt"], env=env, text=True)
    inserts = "\n".join(x for x in data.splitlines() if x.startswith("INSERT INTO receipt."))
    display = (src / "tests/agent/browser-purchase.sql").read_text()
    display = display[display.index("CREATE TABLE app_obj_source_list"):display.index("INSERT INTO")]
    sql = f"""CREATE DATABASE receipt CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
USE receipt;
CREATE TABLE mup_modu_obj_action (obj_id text,action_id text,action_name text);
{ddl}
{inserts}
{display}
UPDATE ebs_vr_ctl SET res_grid_format='[n=res_id]' WHERE voucher_type IN ('AA','AB');
CREATE USER 'service'@'localhost';
GRANT SELECT,INSERT,UPDATE,DELETE ON receipt.* TO 'service'@'localhost';
CREATE USER 'oracle'@'localhost';
GRANT SELECT ON receipt.* TO 'oracle'@'localhost';
"""
    sp.run([mysql / "bin/mysql", "--no-defaults", "-uroot", f"--socket={tmp}/mysql.sock"],
           input=sql, text=True, check=True, env=env)


def exercise(tmp, env):
    config = tmp / "config"
    config.write_text(json.dumps(dict(listen="127.0.0.1:0", ledgers=[dict(
        id="aa91", driver="mysql", schema="receipt", dsn=f"service@unix({tmp}/mysql.sock)/receipt",
        isolatedDrafts=True, isolatedPosting=True, isolatedReceiptEdits=True,
        browserVouchers=True, timeZone="Asia/Shanghai")])))
    args = [tmp / "oit-server", "-config", config]
    sp.run([*args, "-check-schema"], check=True, env=env)
    log = tmp / "server.log"
    with log.open("w") as out, sp.Popen(args, env=env, stderr=out) as server:
        try:
            for _ in range(120):
                m = re.search(r"OIT listening on 127\.0\.0\.1:(\d+)", log.read_text())
                if server.poll() is not None:
                    raise RuntimeError("oit startup failed")
                if m:
                    sp.run([tmp / "purchase", "-test.v", "-test.run=^TestLivePurchase$"],
                           env=dict(env, PGDATABASE="za45action", ZA45_ACTION_TEST=str(tmp),
                                    ZA39_PORT=m[1], OIT_RELEASE_REPO=str(src)), check=True)
                    return
                time.sleep(.05)
            raise TimeoutError("oit startup")
        finally:
            server.terminate()


def main(tmp):
    env = dict(LC_ALL="C", PATH=f"{mysql}/bin:"+os.environ["PATH"], PGHOST=str(tmp), PGDATABASE="postgres")
    # ZAgent history was sanitized. This commit has the exact same tree as
    # the upstream fixture’s original 4f88c2c, including both seed SQL files.
    fixture.BASE = "42ca14542bbb04b2c8a9fdc222efc9cc70b7a6e0"
    fixture.prepare(tmp, root)
    overlay = tmp / "live.json"
    overlay.write_text(json.dumps({"Replace": {"internal/management/aa_action_test.go":
                         "tests/oit/aa_action_test.go.txt"}}))
    sp.run(["go", "build", "-tags", "oit_wait", "-o", tmp / "oit-tools", "./cmd/oit-tools"], cwd=root, check=True)
    sp.run(["go", "test", "-c", "-overlay", overlay, "-tags", "oit_wait", "-o", tmp / "purchase",
            "./internal/management"], cwd=root, check=True)
    names = sp.check_output([tmp / "purchase", "-test.list=^TestLivePurchase$"], env=env, text=True)
    if names.strip() != "TestLivePurchase":
        raise RuntimeError("Go test overlay missing")
    db = tmp / "pg"
    sp.run(["initdb", "-D", db, "-A", "trust", "--no-locale", "-E", "UTF8"], env=env, check=True, stdout=sp.DEVNULL)
    cmd = [mysql / "bin/mysqld", "--no-defaults", f"--basedir={mysql}", f"--datadir={tmp}/my",
           f"--log-error={tmp}/my.log"]
    sp.run([*cmd, "--initialize-insecure"], check=True, env=env)
    sp.run(["pg_ctl", "-D", db, "-o", f"-k {tmp} -h ''", "-l", tmp / "pg.log", "-w", "start"], env=env, check=True)
    try:
        sp.run(["createdb", "za45action"], env=env, check=True)
        with sp.Popen([*cmd, "--skip-networking", "--mysqlx=OFF", f"--socket={tmp}/mysql.sock",
                       f"--pid-file={tmp}/my.pid"], env=env) as server:
            try:
                for _ in range(200):
                    if (tmp / "mysql.sock").is_socket():
                        break
                    time.sleep(.05)
                load(tmp, env)
                exercise(tmp, env)
            finally:
                server.terminate()
    finally:
        sp.run(["pg_ctl", "-D", db, "-m", "fast", "-w", "stop"], env=env, check=True)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="za45-", dir="/tmp") as folder:
        main(Path(folder))
