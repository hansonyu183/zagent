"""Run from ZAgent with the pinned oit-go checkout and a local MySQL 8 distribution."""
from base64 import urlsafe_b64encode
from contextlib import ExitStack
import pty
import termios
import select
import socket
import secrets
import json
import os
from pathlib import Path
import re
import subprocess as sp
import sys
import tempfile
import time

agent = sys.argv[1:] == ["--freehand"]
root = Path(__file__).resolve().parents[2]
src = Path(os.environ["OIT_SRC"]).resolve()
mysql = Path(os.environ["MYSQL_HOME"]).resolve()
if (sp.check_output(["git", "-C", src, "rev-parse", "HEAD"], text=True).strip()
        != "c19d5459f806d388832d4c40c4741d7b9ddd73e5"
        or sp.check_output(["git", "-C", src, "status", "--porcelain"])):
    raise SystemExit("expected clean oit-go #270")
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
    with ExitStack() as stack:
        def start(name, args, settings, **options):
            proc = stack.enter_context(sp.Popen([tmp/name, *args], env=settings, **options))
            stack.callback(proc.terminate)
            return proc

        private = sp.check_output(["openssl", "genpkey", "-algorithm", "ED25519", "-outform", "DER"])
        pub = sp.check_output(["openssl", "pkey", "-inform", "DER", "-pubout", "-outform", "DER"], input=private)
        seed = tmp / "seed"
        seed.touch(mode=0o600)
        seed.write_bytes(private[-32:])
        settings = dict(env, PGDATABASE="za45action", ZAGENT_CONFIRM_SOCKET=str(tmp/"receipts"),
                        ZAGENT_DECISION_SOCKET=str(tmp/"decision"), ZAGENT_CONFIRM_CURRENT_SOCKET=str(tmp/"current"))
        verify = sys.argv[1:] == ["--verify"]
        if verify:
            settings["ZA45_VERIFY"] = "1"
        manager = start("zagent", [], dict(settings, ZAGENT_PORT="0", ZAGENT_PASSWORD=secrets.token_hex(),
                         ZAGENT_CONFIRM_PUBLIC_KEY=urlsafe_b64encode(pub[-32:]).decode().rstrip("=")))
        for _ in range(150):
            if (tmp/"decision").is_socket():
                break
            if manager.poll() is not None:
                raise RuntimeError("manager startup")
            time.sleep(.04)
        else:
            raise TimeoutError("manager startup")

        master, slave = pty.openpty()
        stack.callback(os.close, master)
        stack.callback(os.close, slave)
        parent, requests = socket.socketpair()
        tool, current = socket.socketpair()
        for sock in (parent, requests, tool, current):
            stack.callback(sock.close)
        console = start("oit-confirm", ["-config", config, "-seed", seed, "-confirm", tmp/"zagent-confirm",
                       "-decision", tmp/"decision", "-requests-fd", str(requests.fileno()),
                       "-current-fd", str(current.fileno())], {"PATH": env["PATH"]}, stdin=slave,
                       pass_fds=(requests.fileno(), current.fileno()), stderr=sp.PIPE)
        if not select.select([console.stderr], [], [], 10)[0]:
            raise TimeoutError("OIT startup")
        addr = re.search(rb"OIT listening on 127\.0\.0\.1:(\d+)", console.stderr.readline())
        if not addr:
            raise RuntimeError("OIT startup failed")
        fd = dict(PARENT_FD=str(parent.fileno()), TOOL_FD=str(tool.fileno()), CURRENT_FD=str(current.fileno()))
        if agent:
            socket_path = os.environ["ZA43_SOCKET"]
            engine = ["docker", "-H", "unix://"+socket_path]
            settings.update(ZAGENT_SOCKET=socket_path, DOCKER_HOST="unix://"+socket_path)
            for user in ("worker", "manager"):
                cid = sp.check_output([*engine, "run", "--pull=never", "-d", "--init", "--name", "zagent-"+user,
                                       "--label", "com.zagent.agent="+user, "--network", "none", "--cap-drop", "ALL",
                                       "--security-opt", "no-new-privileges", "--memory", "512m", "--pids-limit", "128",
                                       "za43:freehand"], text=True).strip()
                stack.callback(sp.run, [*engine, "rm", "-fv", cid], check=True)
                settings["ZA45_"+user] = cid
        test = start("purchase", ["-test.v", "-test.run=^TestLivePurchase$"],
                     dict(settings, ZA45_ACTION_TEST=str(tmp), ZA39_PORT=addr[1].decode(), OIT_RELEASE_REPO=str(src), **fd),
                     cwd=root, pass_fds=tuple(map(int, fd.values())))

        def prompt(text):
            data = b""
            while text.encode() not in data:
                if not select.select([master], [], [], 25 if agent else 8)[0]:
                    raise TimeoutError("missing confirmation prompt")
                data += os.read(master, 4096)
            return data.decode()

        def enter(value):
            for _ in range(100):
                if not termios.tcgetattr(slave)[3] & termios.ECHO:
                    os.write(master, (value+"\n").encode())
                    return
                time.sleep(.01)
            raise TimeoutError("terminal echo enabled")

        actions = ("create-from-aa", "edit", "send", "withdraw", "send", "approve", "approve", "unapprove")
        if verify:
            actions = ("create-from-aa", "edit", "send", "approve")
        elif not agent:
            actions += ("send", "approve", "unapprove")
        for i, action in enumerate(actions):
            user = "manager" if action in ("approve", "unapprove") else "worker"
            view = prompt("其他输入取消")
            fields = ["aa91", user, "AA-91", "行 1", "AB-", "("+action+")"]
            if not all(field in view for field in fields):
                raise RuntimeError("unexpected employee display")
            enter("拒绝" if i == 5 else "同意")
            prompt("本人 OIT 口令")
            enter("abc123")
            status = prompt("此回执")
            if "recorded" not in status or "abc123" in status:
                raise RuntimeError("decision unavailable or echoed")
        if test.wait(timeout=12):
            raise RuntimeError("live purchase test failed")


def main(tmp):
    env = dict(LC_ALL="C", PATH=f"{mysql}/bin:"+os.environ["PATH"], PGHOST=str(tmp), PGDATABASE="postgres")
    # ZAgent history was sanitized. This commit has the exact same tree as
    # the upstream fixture’s original 4f88c2c, including both seed SQL files.
    fixture.BASE = "42ca14542bbb04b2c8a9fdc222efc9cc70b7a6e0"
    fixture.prepare(tmp, root)
    sp.run(["go", "build", "-o", tmp / "oit-confirm", "./cmd/oit-confirm"], cwd=src, check=True)
    sp.run(["go", "build", "-tags", "oit_wait", "-o", str(tmp)+"/", "./cmd/oit-tools", "./cmd/oit-purchase",
            "./cmd/zagent", "./cmd/zagent-confirm"], cwd=root, check=True)
    sp.run(["go", "test", "-c", "-tags", "oit_wait", "-o", tmp / "purchase", "./tests/oit/livepurchase"],
           cwd=root, check=True)
    names = sp.check_output([tmp / "purchase", "-test.list=^TestLivePurchase$"], env=env, text=True)
    if names.strip() != "TestLivePurchase":
        raise RuntimeError("Go test missing")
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
