"""Real manager, OIT login and read-only host. Two isolated PostgreSQL clusters."""
from contextlib import ExitStack
from functools import partial
import argparse
import json
import socket
from pathlib import Path
import tempfile
import subprocess
from uuid import UUID

from tests.freehand.inbox import private_database
from tests.freehand.linked import OIT, bind, sql, start
from tests.freehand.quota import governance, management
from tests.scheduler.acceptance import wait
from tests.tools.acceptance import http


def clients(root, manager, seed, host, *, employee=False):
    if not employee:
        seed("edit")
    base = "http://127.0.0.1:" + manager["ZAGENT_PORT"]
    cmd = ["node", "web/memory-test.mjs", base, root / "zagentctl"]
    if employee:
        cmd.append("--employee")
    with subprocess.Popen(cmd,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as runner:
        def resume(text):
            print(text, file=runner.stdin, flush=True)

        if not employee:
            resume(manager["ZAGENT_PASSWORD"])
        codes = []
        for line in runner.stdout:
            event = json.loads(line)
            if event == "forget":
                seed("forget")
                resume("done")
            elif event == "stop":
                host.terminate()
                host.wait(timeout=10)
                resume("done")
            else:
                web, cli, code = event
                codes.append(code)
                assert sql(manager, f"""SELECT code FROM management_operations w
                    JOIN management_operations c USING(actor, action, code, status)
                    WHERE w.id='{UUID(web)}' AND c.id='{UUID(cli)}' AND w.id<>c.id
                      AND action='GET /memory/{{agent}}'""") == [str(code)]
        assert runner.wait() == 0
        assert codes == ([200] if employee else [200, 403, 200, 200, 503])
        print("Web and CLI audit pairs", codes)


def lookup_role(manager):
    sql(manager, """CREATE ROLE lookup LOGIN;
        GRANT SELECT(agent,ledger,operator,state) ON oit_bindings TO lookup;
        GRANT SELECT(agent,kind) ON oit_agents TO lookup;
        GRANT SELECT(id,owner_id,enabled) ON gov_agents TO lookup""")


def verify(stack, *, use_clients=False, use_employee=False):
    private, writer = private_database(stack, "/tmp")
    path = Path(stack.enter_context(tempfile.TemporaryDirectory(dir="/tmp"))) / "preferences"
    if use_employee:
        from tests.runtime import employee_writer
        root, manager, employee_env = employee_writer.install(stack, path)
    else:
        root, manager = management(stack, OIT_URL=OIT, ZAGENT_PREFERENCES_SOCKET=str(path))
        bind(stack, root, manager, governance(root, manager))
    subprocess.run(["go", "build", "-race", "-o", root / "reader", "./cmd/zagent-preferences"], check=True)
    subprocess.run(["go", "test", "-race", "-c", "-o", private / "seed", "./internal/freehandhost/preferences"], check=True)

    def seed(phase):
        subprocess.run([private / "seed", "-test.run=^TestPreferenceFixture$"],
                       env=dict(writer, ZA44_SEED=phase), check=True)

    seed("init")
    sql(writer, """CREATE ROLE projection LOGIN;
        GRANT SELECT(ledger,operator_id,agent,memory_version,preferences) ON freehand_messages TO projection""")
    lookup_role(manager)
    assert sql(manager, "SELECT count(*) FROM management_confirmations") == ["0"]
    def reader():
        env = dict(PGHOST=str(root), PGDATABASE="postgres", PGUSER="lookup",
                   ZAGENT_PREFERENCES_SOCKET=str(path),
                   ZAGENT_PREFERENCES_DSN=f"host={private} user=projection dbname=postgres")
        host = start(stack, env, root / "reader")
        wait(path.is_socket)
        return host

    if use_employee:
        employee_writer.write(employee_env, private, writer)
        return clients(root, manager, seed, reader(), employee=True)
    if use_clients:
        return clients(root, manager, seed, reader())

    api = partial(http, port=manager["ZAGENT_PORT"])
    employee = api("/sessions", dict(ledger="trial", operator="worker", password="abc123"))["token"]
    admin = api("/sessions", dict(operator="admin", password=manager["ZAGENT_PASSWORD"]))["token"]

    def read(token, code=200, version=0, **values):
        result = api("/memory/alice", token=token, want=code)
        assert result == (dict(version=version, preferences=values) if code == 200 else None)

    read(admin, 503)
    host = reader()
    read(employee)
    seed("edit")
    read(employee, version=2, 格式="列表")
    read(admin, version=2, 格式="列表")
    api("/memory/bot", token=employee, want=403)
    api("/memory/bot", token=admin, want=403)
    api("/memory/alice?admin=true", token=employee, want=400)

    def denied(target, admin):
        # Independently challenge the host, without the HTTP handler's gate.
        with socket.socket(socket.AF_UNIX) as conn:
            conn.settimeout(4)
            conn.connect(str(path))
            conn.sendall(json.dumps(dict(Target=target, Admin=admin,
                                         Self=dict(Ledger="trial", Operator="worker"))).encode())
            conn.shutdown(socket.SHUT_WR)
            with conn.makefile() as stream:
                reply = json.load(stream)
            assert reply["Code"] == 403 and not reply["Preferences"]

    denied("bot", False)
    denied("alice", True)
    sql(manager, """INSERT INTO oit_bindings(ledger,operator,agent,is_primary)
        VALUES ('other','worker','alice',false)""")
    read(admin, 409)
    read(employee, version=2, 格式="列表")
    sql(manager, "DELETE FROM oit_bindings WHERE ledger='other'")
    seed("forget")
    read(employee, version=3)
    sql(writer, """UPDATE freehand_messages SET preferences='{"格式":"not-a-choice"}' WHERE message_id='three'""")
    read(admin, 503)
    sql(writer, "UPDATE freehand_messages SET preferences='{}' WHERE message_id='three'")
    sql(manager, "UPDATE oit_bindings SET state='unbound' WHERE agent='alice'")
    read(employee, 403)
    denied("alice", False)
    read(admin, version=3)
    seed("other")
    read(admin, 409)
    assert sql(writer, """SELECT has_column_privilege('projection','freehand_messages','reply','SELECT'),
        has_table_privilege('projection','freehand_messages','UPDATE')""") == ["f|f"]
    assert sql(writer, """SELECT ledger,memory_version,preferences FROM freehand_messages
        ORDER BY ledger,memory_version""") == [
        'trial|1|{"格式": "表格"}', 'trial|2|{"格式": "列表"}', 'trial|3|{}', 'west|1|{"语言": "英文"}']
    assert sql(manager, """SELECT code,count(*) FROM management_operations
        WHERE action='GET /memory/{agent}' GROUP BY code ORDER BY code""") == [
        "200|6", "400|1", "403|3", "409|2", "503|2"]
    assert host.poll() is None


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--employee", action="store_true", help="read one preference written via oit-go #269")
    mode.add_argument("--clients", action="store_true", help="compare Web and CLI on the live host")
    args = parser.parse_args()
    with ExitStack() as stack:
        verify(stack, use_clients=args.clients, use_employee=args.employee)
