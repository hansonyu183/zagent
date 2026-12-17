"""Read a real private GIN index through the standard manager and isolated host."""
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from functools import partial
import json
from pathlib import Path
import socket
import subprocess
import tempfile

from tests.freehand.inbox import private_database
from tests.freehand.linked import OIT, bind, sql, start
from tests.freehand.quota import governance, management
from tests.runtime.preferences import lookup_role
from tests.scheduler.acceptance import wait
from tests.tools.acceptance import http


def verify(stack):
    private, writer = private_database(stack, "/tmp")
    path = Path(stack.enter_context(tempfile.TemporaryDirectory(dir="/tmp"))) / "history"
    root, manager = management(stack, OIT_URL=OIT, ZAGENT_HISTORY_SOCKET=str(path))
    bind(stack, root, manager, governance(root, manager))
    lookup_role(manager)
    subprocess.run(["go", "test", "-c", "-o", private / "seed", "./internal/freehandhost/preferences"], check=True)
    subprocess.run([private / "seed", "-test.run=^TestPreferenceFixture$"],
                   env=dict(writer, ZA44_SEED="history"), check=True)
    # Separate synthetic policy inputs. The reader cannot mint permits.
    sql(writer, """INSERT INTO freehand_messages
        (ledger,operator_id,message_id,agent,conversation,fingerprint,native_session,turn,reply)
        VALUES ('trial','worker','one','alice','thread','x','native-one',1,'violet answer'),
               ('trial','worker','two','alice','other','x','native-two',1,'violet second');
        INSERT INTO freehand_history(ledger,operator_id,agent,native_session,turn,message_id,
            question,words,input_tokens,output_tokens)
        SELECT ledger,operator_id,agent,native_session,turn,message_id,'orchid question',
            to_tsvector('simple','orchid question '||reply),1,1 FROM freehand_messages;
        CREATE TABLE permits AS SELECT 'trial'::text ledger,'worker'::text operator_id,'alice'::text agent,
            'one'::text message_id,'thread'::text conversation,1::bigint turn,
            sha256('orchid question') question_sha256,sha256('violet answer') reply_sha256;
        CREATE VIEW zagent_history_permits AS SELECT * FROM permits;
        CREATE ROLE finder LOGIN;
        GRANT SELECT(ledger,operator_id,agent,message_id,conversation,native_session,turn,reply,
            ab_number,ab_selection,payable_filters,memory_version,preferences) ON freehand_messages TO finder;
        GRANT SELECT(ledger,operator_id,agent,native_session,turn,message_id,question,words)
            ON freehand_history TO finder;
        GRANT SELECT ON zagent_history_permits TO finder""")
    subprocess.run(["go", "build", "-race", "-o", root / "reader", "./cmd/zagent-preferences"], check=True)
    host = start(stack, dict(PGHOST=str(root), PGDATABASE="postgres", PGUSER="lookup",
                            ZAGENT_HISTORY_SOCKET=str(path),
                            ZAGENT_HISTORY_DSN=f"host={private} user=finder dbname=postgres"),
                 root / "reader", "-history")
    wait(path.is_socket)
    api = partial(http, port=manager["ZAGENT_PORT"])
    employee = api("/sessions", dict(ledger="trial", operator="worker", password="abc123"))["token"]
    admin = api("/sessions", dict(operator="admin", password=manager["ZAGENT_PASSWORD"]))["token"]
    visible = [dict(messageId="one", conversationId="thread", turn=1)]

    def search(token, hits, code=200):
        result = api("/history/alice/search", dict(term="violet"), token, code)
        assert result == (dict(hits=hits) if code == 200 else None)

    # Challenge the private reader independently of management's target check.
    with socket.socket(socket.AF_UNIX) as conn:
        conn.settimeout(4)
        conn.connect(str(path))
        conn.sendall(json.dumps(dict(Target="bot", Self=dict(Ledger="trial", Operator="worker"),
                                     Term="violet")).encode())
        conn.shutdown(socket.SHUT_WR)
        with conn.makefile() as stream:
            reply = json.load(stream)
        assert reply["Code"] == 403 and not reply["Hits"]
    search(employee, visible)
    cli = subprocess.check_output([root / "zagentctl", "search", "alice"], env=manager, text=True,
                                  input=manager["ZAGENT_PASSWORD"] + '\n{"term":"orchid"}\n')
    assert json.loads(cli)["data"] == dict(hits=visible)
    api("/history/bot/search", dict(term="violet"), employee, 403)
    # Revoke after initial authorization, while Search waits for the private index.
    with ThreadPoolExecutor(max_workers=1) as pool, subprocess.Popen(
            ["psql", "-XqAt"], env=writer, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True) as lock:
        print("BEGIN; LOCK TABLE freehand_history IN ACCESS EXCLUSIVE MODE; SELECT 1;", file=lock.stdin, flush=True)
        assert lock.stdout.readline().strip() == "1"
        pending = pool.submit(search, employee, None, 403)
        wait(lambda: sql(writer, "SELECT 1 FROM pg_locks WHERE relation='freehand_history'::regclass AND NOT granted"), 2)
        sql(manager, "UPDATE oit_bindings SET state='unbound' WHERE agent='alice'")
        lock.communicate("COMMIT;", timeout=2)
        pending.result()
    sql(manager, "UPDATE oit_bindings SET state='active' WHERE agent='alice'")
    sql(writer, "UPDATE freehand_messages SET ab_number='AB-1' WHERE message_id='one'")
    search(admin, [])
    sql(writer, "UPDATE freehand_messages SET ab_number=NULL; UPDATE permits SET reply_sha256=sha256('different')")
    search(employee, [])
    sql(writer, "UPDATE permits SET reply_sha256=sha256('violet answer')")
    search(admin, visible)
    sql(writer, "INSERT INTO permits SELECT * FROM permits")
    search(admin, None, 503)
    sql(writer, "DELETE FROM permits")
    search(employee, [])
    search(admin, [])
    sql(writer, "DROP VIEW zagent_history_permits")
    search(admin, None, 503)
    sql(writer, """INSERT INTO freehand_messages(ledger,operator_id,message_id,agent,conversation,fingerprint)
        VALUES ('other','worker','one','alice','thread','x')""")
    search(admin, None, 409)
    assert sql(writer, """SELECT count(*),has_table_privilege('finder','freehand_history','UPDATE'),
        has_table_privilege('finder','permits','SELECT') FROM freehand_history""") == ["2|f|f"]
    assert sql(manager, """SELECT code,count(*) FROM management_operations
        WHERE action='POST /history/{agent}/search' GROUP BY code ORDER BY code""") == [
        "200|7", "403|2", "409|1", "503|2"]
    assert host.poll() is None
    print("private history search and CLI, locator only, current source and permit, independent SQL verified")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack)
