"""One real confirmation path. Only called inside the disposable browser fixture."""
from base64 import urlsafe_b64encode
from contextlib import ExitStack
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import pty
import secrets
import select
import socket
import subprocess
import sys
import termios
import time

root = Path(sys.argv[1])
env = dict(LC_ALL="C", PATH=os.environ["PATH"], PGHOST=str(root), PGUSER="postgres", PGDATABASE="postgres")
sql = ["psql", "-XqAt", "-v", "ON_ERROR_STOP=1"]


def process(stack, name, args, settings, **options):
    p = stack.enter_context(subprocess.Popen([root/name, *args], env=settings, **options))
    stack.callback(p.terminate)
    return p


def wait_socket(p, name):
    for _ in range(200):
        assert p.poll() is None
        if (root/name).is_socket():
            return
        time.sleep(.05)
    raise TimeoutError(name)


def enter(master, slave, value):
    for _ in range(100):
        if not termios.tcgetattr(slave)[3] & termios.ECHO:
            os.write(master, (value+"\n").encode())
            return
        time.sleep(.01)
    raise TimeoutError("terminal echo enabled")


def terminal(fd, prompt):
    data = b""
    while prompt.encode() not in data:
        assert select.select([fd], [], [], 10)[0], "missing employee prompt"
        data += os.read(fd, 4096)
    return data.decode()


def exercise(stack):
    private = subprocess.check_output(["openssl", "genpkey", "-algorithm", "ED25519", "-outform", "DER"])
    public = subprocess.check_output(["openssl", "pkey", "-inform", "DER", "-pubout", "-outform", "DER"], input=private)
    (root/"seed").write_bytes(private[-32:])
    settings = dict(env, ZAGENT_CONFIRM_SOCKET=str(root/"receipts"), ZAGENT_CONFIRM_CURRENT_SOCKET=str(root/"current"),
                    ZAGENT_DECISION_SOCKET=str(root/"decision"))
    manager = process(stack, "zagent", [], dict(settings, ZAGENT_PASSWORD=secrets.token_hex(24), ZAGENT_PORT="0",
                      ZAGENT_CONFIRM_PUBLIC_KEY=urlsafe_b64encode(public[-32:]).decode().rstrip("=")))
    wait_socket(manager, "decision")

    (root/"config").write_text(json.dumps(dict(listen="127.0.0.1:0", ledgers=[dict(
        id="east", driver="mysql", schema="isolated", dsn=f"root@unix({root}/mysql.sock)/isolated",
        browserVouchers=True, isolatedDrafts=True, isolatedPosting=True, timeZone="Asia/Shanghai")])))
    master, slave = pty.openpty()
    stack.callback(os.close, master)
    stack.callback(os.close, slave)
    parent, requests = socket.socketpair()
    tool, current = socket.socketpair()
    for s in (parent, requests, tool, current):
        stack.callback(s.close)
        s.settimeout(25)
    upstream = process(stack, "oit", ["-config", root/"config"], dict(PATH=env["PATH"]), stderr=subprocess.PIPE)
    addr = upstream.stderr.readline().decode().strip().split("OIT listening on ")[1]
    console = process(stack, "oit-confirm", ["-oit", addr, "-seed", root/"seed",
                      "-confirm", root/"zagent-confirm", "-decision", root/"decision",
                      "-requests-fd", str(requests.fileno()), "-current-fd", str(current.fileno())],
                      dict(PATH=env["PATH"]), stdin=slave, pass_fds=(requests.fileno(), current.fileno()), stderr=subprocess.PIPE)
    version = json.loads(Path("contracts/manifest.json").read_text())["browserModelVersion"]
    http = HTTPConnection(addr, timeout=5)
    http.request("POST", "/api/v1/_session/signin", json.dumps(dict(ledgerId="east", identifier="manager", password="abc123")),
                 {"Content-Type":"application/json", "X-OIT-Ledger":"east", "X-OIT-Model-Version":version})
    response = http.getresponse()
    assert response.status == 200, response.status
    login = json.load(response)
    login["Model"] = response.getheader("X-OIT-Model-Version")
    http.close()
    server = process(stack, "oit-tools", ["-confirm-current"], dict(settings, OIT_URL="http://"+addr,
                     OIT_RELEASE_REPO=os.getcwd(), OIT_DELEGATION_KEY=secrets.token_hex(32),
                     ZAGENT_OIT_SEAL_KEY=secrets.token_hex(32)), stdin=tool, stdout=tool)
    wait_socket(server, "current")
    subprocess.run(sql, env=env, input="""
INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES ('buyer','a','east','manager',true);
INSERT INTO gov_templates VALUES ('buy','{"tool:oit":"allow","operation:oit:sup.v_ab.create-from-aa":"confirm"}');
INSERT INTO gov_assignments VALUES ('agent:buyer','buy');
INSERT INTO oit_agents VALUES ('buyer','user');
INSERT INTO oit_bindings(ledger,operator,agent,is_primary,state) VALUES ('east','manager','buyer',true,'active');
""", text=True, check=True)
    controls = stack.enter_context(parent.makefile("rwb", buffering=0))
    b = stack.enter_context(current.makefile("rwb", buffering=0))

    def send(stream, obj):
        stream.write(json.dumps(obj).encode()+b"\n")

    for i, (choice, expected) in enumerate([("同意", "approved"), ("拒绝", "rejected")]):
        original = dict(Agent="buyer", Ledger="east", Operator="manager", Login=login, Check=dict(
            phase="permission", action="create-from-aa", number="AB-20260131-001", sourceNumber="AA-1",
            sourceId=2, sourceItemId=2, date="20260131", quantity="2"))
        send(b, dict(Mode="begin", Original=original))
        key = json.loads(b.readline())["result"]
        (root/f"key-{i}").write_text(key)
        send(b, key)
        first = json.loads(b.readline())
        assert first["state"] == "waiting", first["state"]
        if not i:
            changed = dict(original, Check=dict(original["Check"], quantity="3"))
            send(controls, dict(Key=key, Original=changed))
            assert json.loads(controls.readline())["state"] == "not_submitted"
        send(controls, dict(Key=key, Original=original))
        view = terminal(master, "其他输入取消")
        for field in (first["result"], "east", "manager", "AA-1", "行 2", "AB-20260131-001", "20260131", '数量 "2"'):
            assert field in view, field
        enter(master, slave, choice)
        terminal(master, "本人 OIT 口令")
        enter(master, slave, "abc123")
        assert json.loads(controls.readline())["state"] == "recorded"
        assert "abc123" not in terminal(master, "此回执")
        state = subprocess.check_output(sql+["-c", "SELECT state FROM management_confirmations WHERE id='"+first["result"]+"'"],
                                        env=env, text=True).strip()
        assert state == expected, state
        print("Reconciled original, terminal selection, signed decision and SQL", state, flush=True)


with ExitStack() as stack:
    cluster = root/"pg"
    subprocess.run(["initdb", "-D", cluster, "-A", "trust", "-U", "postgres", "--no-locale", "-E", "UTF8"],
                   env=env, check=True, stdout=subprocess.DEVNULL)
    ctl = ["pg_ctl", "-D", cluster, "-w", "-s"]
    subprocess.run(ctl+["-l", root/"pg.log", "-o", f"-k {root} -h ''", "start"], env=env, check=True)
    stack.callback(subprocess.run, ctl+["stop"], env=env, check=True)
    exercise(stack)
