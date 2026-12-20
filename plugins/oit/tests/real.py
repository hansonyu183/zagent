"""Two private MySQL ledgers using only oit-go's synthetic integration fixtures."""

import hashlib
import json
import os
import socket
import subprocess
import time
from contextlib import contextmanager
from pathlib import Path

import httpx
from admin_api import admin_urls
from native import native


@contextmanager
def database(root, oit):
    base = Path(os.environ["MYSQL_HOME"])
    sock = str(root / "mysql.sock")
    args = ["--no-defaults", "--protocol=SOCKET", "--socket=" + sock, "-uroot"]
    server = [
        base / "bin/mysqld",
        "--no-defaults",
        "--basedir=" + str(base),
        "--datadir=" + str(root / "db"),
        "--log-error=" + str(root / "mysql.log"),
    ]

    def sql(statement):
        return subprocess.check_output(
            [base / "bin/mysql", *args, "-BN"], input=statement, text=True
        ).strip()

    subprocess.run([*server, "--initialize-insecure"], check=True)
    proc = subprocess.Popen([
        *server, "--skip-networking", "--mysqlx=OFF", "--socket=" + sock,
        "--pid-file=" + str(root / "mysql.pid"),
    ])
    try:
        for _ in range(300):
            if proc.poll() is not None:
                raise RuntimeError("MySQL startup failed")
            if Path(sock).exists() and subprocess.run(
                [base / "bin/mysqladmin", *args, "ping"],
                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            ).returncode == 0:
                break
            time.sleep(.1)
        else:
            raise RuntimeError("MySQL startup timeout")
        sql("CREATE DATABASE `oit-go`;\n" + (oit / "internal/grant/schema.sql").read_text())
        for ledger, amount in [("east", "11.25"), ("west", "22.50")]:
            script = "\n".join(
                (oit / "tests" / file).read_text()
                for file in ["ledger.sql", "integration/ledger.sql"]
            )
            script = (
                script.replace("SET search_path = isolated;", "USE isolated;")
                .replace("isolated", ledger)
                .replace(":amount", amount)
                .replace("user_id text PRIMARY KEY", "user_id varchar(32) PRIMARY KEY")
                .replace(" numeric", " decimal(18,4)")
            )
            script += "\nUPDATE mup_user SET is_admin='Y' WHERE user_id='manager';\n"
            script += (
                (oit / "tests/integration/browser-purchase.sql").read_text().split("SET GLOBAL")[0]
            )
            if ledger == "east":
                org = (oit / "tests/integration/organization.sql").read_text()
                script += "\n" + org[org.index("INSERT INTO mup_modu VALUES ('ebm')") :].replace(
                    "to_char(now() at time zone 'Asia/Shanghai','YYYYMMDD')", "'20260101'"
                )
            sql(script)
        yield sql
    finally:
        proc.terminate()
        proc.wait()


@contextmanager
def server(root):
    config = root / "config"
    with (root / "audit").open("a") as log:
        proc = subprocess.Popen([os.environ["OIT_BINARY"], "-config", config], stderr=log)
        try:
            for _ in range(100):
                assert proc.poll() is None, "oit startup failed"
                try:
                    with socket.create_connection(
                        ("127.0.0.1", int(json.loads(config.read_text())["listen"].split(":")[1])),
                        timeout=1,
                    ):
                        break
                except OSError:
                    time.sleep(0.1)
            yield
        finally:
            proc.terminate()
            proc.wait()


def run(root, oit, package):
    contracts = oit / "contracts"
    version = json.loads((contracts / "manifest.json").read_text())["version"]
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        address = "127.0.0.1:" + str(sock.getsockname()[1])
    url = "http://" + address
    secret = os.urandom(32).hex()
    settings = dict(
        listen=address,
        ledgers=[
            dict(
                id=x,
                driver="mysql",
                schema=x,
                dsn=f"root@unix({root}/mysql.sock)/{x}",
                browserVouchers=True,
                partyLedgers=x == "east",
                isolatedDrafts=True,
                isolatedPosting=True,
                timeZone="Asia/Shanghai",
            )
            for x in ["east", "west"]
        ],
        grants=dict(
            dsn=f"root@unix({root}/mysql.sock)/oit-go",
            clients={"sync": hashlib.sha256(secret.encode()).hexdigest()},
        ),
    )
    (root / "config").write_text(json.dumps(settings))
    read = dict(path="/sup/v_ab/by-number/AB-1", method="GET")
    with (
        database(root, oit) as sql,
        native(root, package, contracts) as (admin, a, b, model),
        httpx.Client(base_url=url, trust_env=False) as client,
    ):

        admin_url, _ = admin_urls(admin.client, admin.headers)

        def manage(action, **data):
            res = admin.client.post(
                admin_url, json=dict(action=action, **data), headers=admin.headers
            )
            if not res.is_success:
                print("admin", action, res.status_code, res.text[:120])
            res.raise_for_status()
            return res.json()["bindings"]

        def login(ledger):
            headers = {"X-OIT-Ledger": ledger}
            result = (
                client.post(
                    "/api/v1/_session/token",
                    headers=headers,
                    json=dict(operator="manager", password="abc123"),
                )
                .raise_for_status()
                .json()
            )
            return dict(ledger=ledger, session={k: result[k] for k in ("token", "csrfToken")})

        def call(user, agent="default", **args):
            value = json.loads(user.chat(model, "oit_call", {**read, **args}, b.uid, agent))
            print(
                "call",
                agent,
                args.get("ledger", "east"),
                value.get("error", value.get("data", {}).get("receipt", {}).get("nativeAmount")),
            )
            return value if "error" in value else value["data"]["receipt"]

        with server(root):
            manage(
                "configure",
                url=url,
                client="sync",
                secret=secret,
                ledgers=["east", "west"],
                default="east",
                version=version,
            )
            for ledger in ["east", "west"]:
                auth = login(ledger)
                pairs = [dict(user=a.uid, operator="worker")]
                if ledger == "east":
                    pairs.append(dict(user=b.uid, operator="manager"))
                manage("bind", **auth, pairs=pairs)
                issued = manage("issue", **auth)
                print("issued", [r["status"] for r in issued])
                assert all(r["status"] == "active" for r in issued)
            assert float(call(a)["nativeAmount"]) == 11.25
            assert float(call(a, "second", ledger="west")["nativeAmount"]) == 22.5
            assert "error" in call(b, ledger="west")
            assert "不可见" in call(b)["error"]
            assert json.loads(a.chat(model, "oit_apis", {"keyword": "by-number"}, b.uid))["apis"]
            query = dict(
                method="POST",
                path="/ebm/ebm_rep.pay/books/bills/read",
                body=dict(domain="party-ledgers", kind="C", view="bills", limit=25),
            )
            bills = json.loads(a.chat(model, "oit_call", query, b.uid))
            assert "error" not in bills, bills.get("error")
            ids = {item["billId"] for item in bills["data"]["items"]}
            assert 1 in ids and 2 not in ids
            print("payables scope ok")
            assert {n for n in model.tools if n.startswith("oit_")} == {"oit_call", "oit_apis"}
        with server(root):
            assert float(call(a, "second")["nativeAmount"]) == 11.25
            assert (
                sql("SELECT count(*) FROM `oit-go`.session_grant_events WHERE action='renew'")
                == "1"
            )
            sql("DELETE FROM east.mup_role_priv WHERE role_id='buyer'")
            assert "error" in call(a)
            assert not json.loads(a.chat(model, "oit_apis", {"module": "sup"}, a.uid))["apis"]
            auth = login("east")
            rows = manage("revoke", **auth, users=[a.uid])
            assert any(
                r["user"] == a.uid and r["ledger"] == "east" and r["status"] == "revoked"
                for r in rows
            )
            assert "error" in call(a, "second")
            audit = (root / "audit").read_text()
            for op in ("worker", "manager"):
                assert any(
                    "grant access" in line and "operator=" + op in line and "v_ab" in line
                    for line in audit.splitlines()
                )
            assert secret not in audit
            print("real ok", version)


if __name__ == "__main__":
    root = Path(os.environ["PLUGIN_LAB"]) / "real"
    root.mkdir()
    run(root, Path(os.environ["OIT_SOURCE"]), Path(os.environ["OIT_PACKAGE"]))
