"""Exercise signed OIT text messages using private platform, channel and Inbox databases."""

import json
import os
import subprocess
import sys
from contextlib import ExitStack
from pathlib import Path

from tests.freehand.linked import OIT, sql
from tests.runtime.host import cold_hot
from tests.runtime.wake import install_personal


def source():
    src = Path(os.getenv("OIT_SRC", "../oit-go")).resolve()
    rev = "afb98ecafd196ab84483df399cad1191408ff92a"
    assert subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=src, text=True).strip() == rev
    assert not subprocess.check_output(["git", "status", "--porcelain"], cwd=src)
    return src


def signer(root, src, host):
    files = {
        "ZA40_KEY": str(root / "message.pub"),
        "ZA40_PREPARED": str(root / "messages.json"),
    }
    subprocess.run(["createdb", "channel"], env=host, check=True)
    channel = {k: host[k] for k in ("PGHOST", "PGUSER", "PATH")}
    channel.update(files, PGDATABASE="channel", HOME=os.environ["HOME"], GOPROXY="off")
    subprocess.run(
        [
            "psql",
            "-Xq",
            "-v",
            "ON_ERROR_STOP=1",
            "-f",
            src / "internal/firstsend/schema.sql",
        ],
        env=channel,
        check=True,
    )
    overlay = root / "overlay.json"
    fixture_go = Path(__file__).resolve().parent / "testdata/prepare.go"
    overlay.write_text(
        json.dumps({"Replace": {str(src / "cmd/oit/httpapi/za40prepare_test.go"): str(fixture_go)}})
    )
    subprocess.run(
        [
            "go",
            "test",
            "-c",
            "-o",
            root / "sign",
            "-mod=readonly",
            f"-overlay={overlay}",
            "./cmd/oit/httpapi",
        ],
        cwd=src,
        env=channel,
        check=True,
    )

    return files, channel


def verify(stack, payable=False):
    src = source()
    host, _, cid, _ = install_personal(stack)
    root = Path(host["PGHOST"])
    probe = root / "signed"
    subprocess.run(
        ["go", "test", "-race", "-c", "-o", probe, "./adapters/freehand/firstsend"],
        check=True,
    )
    subprocess.run(["createdb", "inbox"], env=host, check=True)
    files, channel = signer(root, src, host)
    if payable:
        # Synthetic permission metadata only. No accounting rows or report data.
        sql(
            dict(host, PGDATABASE="ledger"),
            """
            SET search_path=isolated;
            CREATE TABLE mup_user_role (user_id text, role_id text);
            CREATE TABLE mup_role_priv (role_id text,priv_obj_id text,actions text);
            CREATE TABLE mup_priv_obj_limit (priv_obj_id text,op text,limit_val text,user_attr_id text,obj_attr_id text);
            CREATE TABLE mup_user_limit (user_limit_id int,user_id text,obj_id text,attr_id text);
            CREATE TABLE mup_user_limit_val (user_limit_id int,val text);
            INSERT INTO mup_user_role VALUES ('worker','buyer');
            INSERT INTO rep_ds VALUES ('ds_012','Payable detail');
            INSERT INTO mup_modu VALUES ('rep_ds');
            INSERT INTO mup_modu_obj VALUES ('ds_ds_012','rep_ds');
            INSERT INTO mup_priv_obj VALUES ('ds_ds_012','ds_ds_012','Payable detail');
            INSERT INTO mup_role_priv VALUES ('buyer','rep_ds','E'),('buyer','ds_ds_012','A'),('buyer','ebm_rep.pay','A');
        """,
        )
        channel["ZA40_PAYABLE"] = files["ZA40_PAYABLE"] = "1"
    subprocess.run([root / "sign", "-test.run=^TestPrepareSigned$"], env=channel, check=True)

    def deliver(phase):
        tests = "^Test(FirstSend|MessageVector|ReferenceVectors)$" if phase == "cold" else "^TestFirstSend$"
        subprocess.run(
            [probe, "-test.v", f"-test.run={tests}", "-test.timeout=45s"],
            env=dict(
                host,
                **files,
                ZA40_PHASE=phase,
                OIT_URL=OIT,
                ZA40_VECTORS=str(src / "internal/firstsend/testdata"),
            ),
            check=True,
        )

    cold_hot(cid, deliver)
    inbox = dict(host, PGDATABASE="inbox")
    cols = "ledger,operator_id,message_id,conversation_id,fingerprint,payable_filters"
    upstream = sql(channel, f"SELECT {cols} FROM oit_channel.first_send ORDER BY message_id")
    received = sql(
        inbox,
        "SELECT ledger,operator_id,message_id,conversation,fingerprint,payable_filters FROM freehand_messages WHERE agent='alice' AND reply IS NOT NULL ORDER BY message_id",
    )
    assert len(upstream) == 2 and upstream == received
    assert sql(inbox, "SELECT count(*), count(DISTINCT native_session) FROM freehand_messages") == ["2|1"]
    print("oit-go", src, "cold + hot, two matching deliveries, one native session")


if __name__ == "__main__":
    with ExitStack() as stack:
        verify(stack, payable=sys.argv[1:] == ["--payable"])
