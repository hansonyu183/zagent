"""Freehand history acceptance in a disposable PostgreSQL cluster."""

import argparse
import json
import os
import subprocess
import tempfile
from contextlib import ExitStack
from pathlib import Path

from tests.freehand import history
from tests.freehand.acceptance import docker, turn, upload
from tests.freehand.quota import postgres

APPROVED = ["blue sample", "green sample", "orange sample"]
SCOPE = "agent=:'agent' AND sid=:'sid'"
SCHEMA = """
CREATE TABLE turns (
    agent text, sid text, body jsonb NOT NULL,
    n integer GENERATED ALWAYS AS ((body->>'turn')::int) STORED,
    digest text,
    words tsvector GENERATED ALWAYS AS (
        to_tsvector('simple', (body->>'user') || ' ' || (body->>'assistant'))
    ) STORED,
    PRIMARY KEY (agent, sid, n)
);
CREATE INDEX turns_words ON turns USING gin(words);
"""
# Put the checkpoint on the batch's last row in the same append-only statement.
APPEND = """
INSERT INTO turns (agent,sid,body,digest)
SELECT :'agent', :'sid', item, CASE WHEN (item->>'turn')::int = :last THEN :'digest' END
FROM jsonb_array_elements(:'rows'::jsonb) item
"""


def sources(sql, sid):
    # Trusted fixture provenance, independent of the stored text and any reference supplied.
    sql(
        """
        CREATE TABLE permits (agent text, sid text, source text, PRIMARY KEY (agent, sid, source));
        INSERT INTO permits VALUES ('alice',:'sid','A'), ('alice',:'sid','B');
        CREATE VIEW readable AS
        SELECT t.* FROM turns t
        JOIN (VALUES (1,'A'), (2,'B'), (3,'B')) AS origin(n,source) ON t.n=origin.n
        JOIN permits p ON (p.agent,p.sid,p.source)=(t.agent,t.sid,origin.source);
    """,
        sid=sid,
    )


def verify_revocation(sql, ask, sync, search, alice, sid):
    def cite(n):
        raw = sql("SELECT body FROM readable WHERE n=:'n';", n=n)
        return json.loads(raw) if raw else None

    before = search("alice", sid, "sample")
    assert [row["user"] for row in before] == APPROVED[:2]
    assert search("alice", sid, "blue") == before[:1]
    removed, retained = [row["turn"] for row in before]
    assert [cite(removed), cite(retained)] == before
    sql("DELETE FROM permits WHERE agent='alice' AND source='A';")

    def check_visible(texts):
        assert [row["user"] for row in search("alice", sid, "sample")] == texts
        assert not search("alice", sid, "blue")
        assert cite(removed) is None and cite(retained) == before[1]

    check_visible(APPROVED[1:2])
    assert ask("alice", APPROVED[2], sid) == sid
    assert sync("alice", sid) == 1
    check_visible(APPROVED[1:])
    native, _ = history.delta(alice, sid, approved=APPROVED)
    stored = sql(f"SELECT json_agg(body ORDER BY n) FROM turns WHERE {SCOPE};", agent="alice", sid=sid)
    assert json.loads(stored) == native and native[:2] == before
    print(
        "synthetic source revoked, search and old references filtered before and after sync, history retained"
    )


def database(root, name="postgres"):
    def sql(statement, **params):
        args = ["psql", "-XAtq", "-v", "ON_ERROR_STOP=1"]
        for key, value in params.items():
            args.extend(["-v", f"{key}={value}"])
        return subprocess.check_output(
            args,
            input=statement,
            text=True,
            env={"PATH": os.environ["PATH"], "PGHOST": str(root), "PGUSER": "postgres", "PGDATABASE": name},
        ).strip()

    return sql


def read_checkpoint(sql, agent, sid):
    raw = sql(
        f"SELECT json_build_array(n,digest) FROM turns WHERE {SCOPE} ORDER BY n DESC LIMIT 1;",
        agent=agent,
        sid=sid,
    )
    return json.loads(raw) if raw else None


def collect(sql, box, agent, sid, approved, statement, **params):
    batch = history.delta(box, sid, read_checkpoint(sql, agent, sid), approved=approved)
    if batch is None:
        return None
    rows, (last, digest) = batch
    if rows:
        sql(
            statement,
            **params,
            agent=agent,
            sid=sid,
            rows=json.dumps(rows),
            last=last,
            digest=digest,
        )
    return len(rows)


def verify(stack, root, args):
    if args.periodic:
        from tests.freehand import periodic, restore

        restore.isolate(root)
    ctl = postgres(stack, root)
    alice = periodic.managed(stack, root) if args.periodic else history.sandbox(stack)
    boxes = {"alice": alice}

    sql = database(root)

    def ask(agent, text, sid=None):
        message = {"message": text}
        if sid:
            message["session"] = sid
        return turn(boxes[agent], message, run=history.CAPTURE)["session"]

    def checkpoint(agent, sid):
        return read_checkpoint(sql, agent, sid)

    def sync(agent, sid, rollback=False):
        statement = "BEGIN;" + APPEND + ";ROLLBACK;" if rollback else APPEND
        return collect(sql, boxes[agent], agent, sid, APPROVED, statement)

    sql(SCHEMA)
    if args.periodic:
        return periodic.verify(root, ctl, sql, ask, sync, checkpoint, APPROVED, alice)

    relation = "readable" if args.revoke else "turns"

    def search(agent, sid, query):
        raw = sql(
            f"""SELECT json_agg(body ORDER BY n) FROM {relation}
                      WHERE {SCOPE} AND words @@ plainto_tsquery('simple', :'query');""",
            agent=agent,
            sid=sid,
            query=query,
        )
        return json.loads(raw) if raw else []

    sid = ask("alice", APPROVED[0])
    if args.revoke or args.person or args.concurrent:
        assert ask("alice", APPROVED[1], sid) == sid
        assert sync("alice", sid) == 2
        sources(sql, sid)
    if args.revoke:
        return verify_revocation(sql, ask, sync, search, alice, sid)
    if not args.concurrent:
        boxes["bob"] = history.sandbox(stack)
    if args.person or args.concurrent:
        from tests.freehand.person import verify_access

        if args.person:
            bob = ask("bob", APPROVED[2])
            assert sync("bob", bob) == 1
            sql("INSERT INTO permits VALUES ('bob',:'sid','A');", sid=bob)
        return verify_access(
            stack, root, args.person or args.concurrent, sql, concurrent=bool(args.concurrent)
        )
    upload(alice, "/workspace/.freehand/auth.json", json.dumps({"token": history.CANARY}))
    other = ask("alice", APPROVED[1])
    bob = ask("bob", APPROVED[2])
    assert sync("alice", sid) == sync("alice", other) == sync("bob", bob) == 1
    assert sync("bob", sid) is None
    assert not search("bob", sid, "sample") and not search("alice", bob, "sample")
    assert [r["user"] for r in search("alice", other, "sample")] == [APPROVED[1]]
    assert [r["user"] for r in search("bob", bob, "sample")] == [APPROVED[2]]

    first = checkpoint("alice", sid)
    for message in APPROVED[1:]:
        assert ask("alice", message, sid) == sid
    assert sync("alice", sid, rollback=True) == 2
    assert checkpoint("alice", sid) == first and len(search("alice", sid, "sample")) == 1
    assert sync("alice", sid) == 2
    expected, cursor = history.delta(alice, sid, approved=APPROVED)
    subprocess.run([*ctl, "-l", root / "pg.log", "restart"], check=True)
    assert checkpoint("alice", sid) == cursor
    assert search("alice", sid, "recorded") == expected
    assert search("alice", sid, "green recorded") == expected[1:2]
    plan = sql(
        "SET enable_seqscan=off; EXPLAIN ANALYZE SELECT n FROM turns WHERE words @@ plainto_tsquery('simple','green');"
    )
    assert "Bitmap Index Scan on turns_words" in plan
    print("PostgreSQL restart, GIN search, owner/session filters and batch rollback verified")

    docker("exec", alice, "sh", "-c", "echo completed > work")
    assert sync("alice", sid) == 0
    assert ask("alice", "unapproved", sid) == sid
    assert sync("alice", sid) is None
    assert ask("alice", "token=" + history.CANARY, other) == other
    assert sync("alice", other) is None
    assert checkpoint("alice", sid) == cursor and search("alice", sid, "sample") == expected
    assert docker("exec", alice, "cat", "work") == "completed"
    stored = sql("SELECT json_agg(turns) FROM turns;")
    assert len(json.loads(stored)) == 5
    assert history.CANARY not in stored and "unapproved" not in stored
    print("replay, new work and rejection before database write verified")


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("requires assertions")
    parser = argparse.ArgumentParser()
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--revoke", action="store_true")
    mode.add_argument("--periodic", action="store_true")
    mode.add_argument("--person", type=Path, help="clean detached #94 worktree")
    mode.add_argument("--concurrent", type=Path, help="overlap source revocation with reads on #94")
    args = parser.parse_args()
    with ExitStack() as stack:
        verify(stack, Path(stack.enter_context(tempfile.TemporaryDirectory(dir="/tmp"))).resolve(), args)
