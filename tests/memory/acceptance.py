"""#44 end-to-end acceptance: native memory directives, platform sync and
index, sealing after source revocation, admin view, and snapshot restore
verification. Run from the repository root against a dedicated Linux Docker
engine and a private PostgreSQL cluster; synthetic data only.

Prerequisites follow docs/memory.md: dedicated engine (ZAGENT_SOCKET and
DOCKER_HOST pointing at it), Go with cached modules, initdb/pg_ctl/psql on
PATH, free port range untouched (loopback is unused), private TMPDIR.
"""

import hashlib
import json
import os
import subprocess
import sys
import tempfile
import uuid
from contextlib import ExitStack
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
PREFIX = "c44-" + uuid.uuid4().hex[:10]
IMAGE = "za44:mem"
AGENT = "alice"
RESTORE_DB = "za44_restore"


def run(*args, env=None, **kwargs):
    return subprocess.run(args, check=True, env=env, **kwargs)


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True, timeout=70).strip()


def psql(env, db, query):
    return (
        subprocess.check_output(["psql", "-XAtc", query, db], env=env, text=True)
        .strip()
    )


def go_test(stack, root, phase, private, platform, box, socket, **extra):
    env = {
        k: v for k, v in os.environ.items() if not k.startswith("ZA44_")
    }
    env.update(
        ZA44_PHASE=phase,
        ZA44_PRIVATE=f"host={root} dbname={private}",
        ZA44_PLATFORM=f"host={root} dbname={platform}",
        ZA44_BOX=box,
        ZAGENT_SOCKET=socket,
        **extra,
    )
    run(
        "go", "test", "-count=1", "-v",
        "-run", r"^TestMemory(Directive|Sync|Admin)$",
        "./internal/freehandhost",
        env=env,
    )


def box_file_sha(box, path):
    out = docker("exec", box, "sha256sum", path)
    return out.split()[0]


def main():
    if not os.environ.get("DOCKER_HOST", "").startswith("unix://"):
        raise SystemExit("point DOCKER_HOST and ZAGENT_SOCKET at the dedicated engine")
    socket = os.environ["ZAGENT_SOCKET"]
    os.chdir(ROOT)
    with ExitStack() as stack:
        docker("build", "-t", IMAGE, "adapters/freehand")
        pgroot = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="za44-", dir="/tmp"))).resolve()
        from tests.freehand.quota import postgres

        postgres(stack, pgroot)
        env = {k: v for k, v in os.environ.items() if not k.startswith("PG")}
        env.update(PGHOST=str(pgroot), PGUSER="postgres", PGDATABASE="postgres")
        run("createdb", "-h", str(pgroot), "-U", "postgres", "za44_platform")
        run("createdb", "-h", str(pgroot), "-U", "postgres", "za44_private")
        live = {**env, "PGDATABASE": "za44_platform"}
        restored = {**env, "PGDATABASE": RESTORE_DB}

        from tests.freehand.configuration import offline_sandbox

        box = offline_sandbox(stack, IMAGE, agent=AGENT)
        print("sandbox:", box, docker("exec", box, "python", "-I", "/opt/freehand-memory.py", "search").strip())

        # 1. Native directive turns through the real adapter: remember, refuse
        #    credential, remember with business source, search, update, forget.
        go_test(stack, pgroot, "directive", "za44_private", "za44_platform", box, socket)

        # 2. Owner identity for sealing checks, then platform sync: mirror,
        #    provenance, history, deletion propagation.
        psql(
            live,
            "za44_platform",
            "INSERT INTO gov_agents(id,department,ledger,operator) VALUES('alice','','trial','worker') "
            "ON CONFLICT (id) DO NOTHING",
        )
        go_test(stack, pgroot, "sync", "za44_private", "za44_platform", box, socket)

        before = {
            "messages": psql(live, "za44_platform", "SELECT count(*) FROM freehand_messages"),
            "directive_turns": psql(live, "za44_platform", "SELECT count(*) FROM freehand_messages WHERE kind='directive'"),
            "sessions_touched": psql(
                live,
                "za44_platform",
                "SELECT count(*) FROM freehand_messages WHERE kind='directive' AND native_session IS NOT NULL",
            ),
            "entries": psql(live, "za44_platform", "SELECT count(*) FROM memory_entries WHERE agent='alice' AND NOT deleted"),
            "history": psql(live, "za44_platform", "SELECT count(*) FROM memory_history WHERE agent='alice'"),
            "usage": psql(live, "za44_platform", "SELECT count(*) FROM gov_usage WHERE agent='alice'"),
            "memory_sha": box_file_sha(box, "/workspace/.freehand/memory.json"),
        }
        print("before snapshot:", json.dumps(before, ensure_ascii=False))
        assert before["usage"] == "0", "directives must not consume model quota"
        assert before["sessions_touched"] == "0", "directive turns must not create native sessions"

        # 3. Snapshot the platform database like the nightly backup does.
        dump = pgroot / "platform.dump"
        run("pg_dump", "--format=custom", "--no-owner", "--no-acl", "-f", str(dump), "za44_platform", env=live)
        run("createdb", "-h", str(pgroot), "-U", "postgres", "-T", "template0", RESTORE_DB)
        stack.callback(run, "dropdb", "-h", str(pgroot), "-U", "postgres", "--if-exists", RESTORE_DB)
        run("pg_restore", "--no-owner", "--no-acl", "-d", RESTORE_DB, str(dump), env=env)

        # 4. New work after the snapshot: live memory keeps growing and the
        #    restore must not see or overwrite it.
        out = docker(
            "exec", box, "python", "-I", "/opt/freehand-memory.py",
            "remember", "新的售后联系人 张三", "--session", "",
        )
        assert json.loads(out)["ok"], out
        go_test(stack, pgroot, "sync", "za44_private", "za44_platform", box, socket)

        # 5. Revoke the AB-9 source: sync seals the entry, writes the seal
        #    back to the sandbox store, and searches come back empty.
        go_test(stack, pgroot, "sync", "za44_private", "za44_platform", box, socket, ZA44_DENY_AB="AB-9")
        store = json.loads(docker("exec", box, "cat", "/workspace/.freehand/memory.json"))
        sealed = {e["id"]: e.get("sealed", False) for e in store["entries"]}
        assert sealed.get("m2") is True, sealed
        print("workspace seals:", sealed)

        # 6. Administrator view without extra approval; anonymous denied.
        admin_password = "za44-" + uuid.uuid4().hex
        go_test(stack, pgroot, "admin", "za44_private", "za44_platform", box, socket, ZA44_ADMIN_PASSWORD=admin_password)

        # 7. Independent readback of the restored copy: history, provenance
        #    and important changes intact; snapshot state preserved; the new
        #    post-snapshot work exists only in the live database.
        check = {
            "m2": psql(
                restored,
                RESTORE_DB,
                "SELECT content||'|'||revision||'|'||sealed||'|'||deleted||'|'||ledger||'|'||operator_id||'|'||message_id||'|'||turn "
                "FROM memory_entries WHERE agent='alice' AND id='m2'",
            ),
            "m2_history": psql(restored, RESTORE_DB, "SELECT count(*) FROM memory_history WHERE agent='alice' AND id='m2'"),
            "m1_deleted": psql(restored, RESTORE_DB, "SELECT deleted FROM memory_entries WHERE agent='alice' AND id='m1'"),
            "m3_absent": psql(restored, RESTORE_DB, "SELECT count(*) FROM memory_entries WHERE agent='alice' AND id='m3'"),
            "index": psql(
                restored,
                RESTORE_DB,
                "SELECT count(*) FROM pg_indexes WHERE schemaname='public' AND indexname='memory_search_idx'",
            ),
            "live_m2_sealed": psql(live, "za44_platform", "SELECT sealed FROM memory_entries WHERE agent='alice' AND id='m2'"),
            "live_m3": psql(live, "za44_platform", "SELECT content FROM memory_entries WHERE agent='alice' AND id='m3'"),
            "live_history": psql(live, "za44_platform", "SELECT count(*) FROM memory_history WHERE agent='alice' AND id='m2'"),
        }
        print("restore readback:", json.dumps(check, ensure_ascii=False))
        assert check["m2"].startswith("AB9 金额已复核|2|false|false|trial|worker|r3|3"), check["m2"]
        assert check["m2_history"] == "1", check
        assert check["m1_deleted"] == "t", check
        assert check["m3_absent"] == "0", "restore must not contain post-snapshot work"
        assert check["index"] == "1", "search index missing after restore"
        assert check["live_m2_sealed"] == "t", "live mirror lost the revocation"
        assert "张三" in check["live_m3"], "live mirror lost post-snapshot work"
        assert check["live_history"] == "1", "live history lost"
        # Live usage and turns are untouched by the restore exercise.
        assert psql(live, "za44_platform", "SELECT count(*) FROM freehand_messages") == before["messages"]
        assert box_file_sha(box, "/workspace/.freehand/memory.json") != before["memory_sha"]
        print("PASS #44 memory acceptance:", json.dumps({"before": before, "restore": check}, ensure_ascii=False))


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("enable assertions")
    main()
