"""Real manager, OIT login and read-only host. Two isolated PostgreSQL clusters."""
from contextlib import ExitStack
from functools import partial
import json
import socket
from pathlib import Path
import tempfile
import subprocess

from tests.freehand.inbox import private_database
from tests.freehand.linked import OIT, bind, sql, start
from tests.freehand.quota import governance, management
from tests.scheduler.acceptance import wait
from tests.tools.acceptance import http


def verify(stack):
    private, writer = private_database(stack, "/tmp")
    path = Path(stack.enter_context(tempfile.TemporaryDirectory(dir="/tmp"))) / "preferences"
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
    sql(manager, """CREATE ROLE lookup LOGIN;
        GRANT SELECT(agent,ledger,operator,state) ON oit_bindings TO lookup;
        GRANT SELECT(agent,kind) ON oit_agents TO lookup;
        GRANT SELECT(id,owner_id,enabled) ON gov_agents TO lookup""")
    assert sql(manager, "SELECT count(*) FROM management_confirmations") == ["0"]
    api = partial(http, port=manager["ZAGENT_PORT"])
    employee = api("/sessions", dict(ledger="trial", operator="worker", password="abc123"))["token"]
    admin = api("/sessions", dict(operator="admin", password=manager["ZAGENT_PASSWORD"]))["token"]

    def read(token, code=200, version=0, **values):
        result = api("/memory/alice", token=token, want=code)
        assert result == (dict(version=version, preferences=values) if code == 200 else None)

    read(admin, 503)
    env = dict(PGHOST=str(root), PGDATABASE="postgres", PGUSER="lookup",
               ZAGENT_PREFERENCES_SOCKET=str(path),
               ZAGENT_PREFERENCES_DSN=f"host={private} user=projection dbname=postgres")
    host = start(stack, env, root / "reader")
    wait(path.is_socket)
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
    with ExitStack() as stack:
        verify(stack)
