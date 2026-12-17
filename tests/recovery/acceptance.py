"""Run only on a disposable empty engine and isolated PG cluster with synthetic data."""
from functools import partial
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tarfile
import tempfile
import time
from urllib.error import URLError

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "tools"))
from acceptance import command, docker, http as request

http = partial(request, port=18852)


def wait(check):
    for _ in range(240):
        try:
            if check():
                return
        except URLError:
            pass
        time.sleep(.2)
    raise AssertionError("timeout")


def sql(query, db=None):
    return command("psql", "-XAt", "-v", "ON_ERROR_STOP=1", "-d",
                   db or os.environ["PGDATABASE"], "-c", query)


def run(root, restored, processes, owned):
    for k in list(os.environ):
        if k.startswith(("RESTIC_", "AWS_", "OIT_", "ZAGENT_TOOL_")):
            del os.environ[k]
    password = secrets.token_hex(32)
    assets = root / "assets"
    assets.mkdir()
    (assets / "settings").write_text("synthetic")
    repos = []
    for i in range(2):
        key = root / f"key-{i}"
        key.write_text(secrets.token_hex(32))
        key.chmod(0o600)
        repo = root / f"vault-{i}"
        command("restic", "--no-cache", "-r", repo, "-p", key, "init")
        repos.append(dict(repo=str(repo), passwordFile=str(key)))
    config = root / "backup.json"
    config.write_text(json.dumps(dict(targets=repos, assets=str(assets), schedule=None)))
    os.environ.update(ZAGENT_PASSWORD=password, ZAGENT_PORT="18852", ZAGENT_BACKUP_CONFIG=str(config))
    command("go", "build", "-o", str(root) + "/", "./cmd/zagent", "./cmd/zagent-recovery", "./cmd/zagentctl", "./cmd/zagent-scheduler")
    processes.append(subprocess.Popen([root / "zagent"]))
    wait(lambda: processes[0].poll() is None and http("/status", want=401) is None)
    token = http("/sessions", {"operator": "admin", "password": password})["token"]

    def govern(action, want=200, **q):
        return http("/governance/" + action, q, token, want)

    def backup(action, want=200, **q):
        return http("/recovery/" + action, q, token, want)

    def box(verb, body=b"", want=204):
        return http("/sandboxes/alpha" + verb, body, token, want)

    govern("create", kind="user", id="owner")
    govern("create", kind="dedicated", id="alpha", owner="owner", department="sales")
    govern("activate", agent="alpha", enabled=True)
    govern("template", name="work", rules={"tool:files": "allow", "tool:scheduler": "allow"})
    govern("assign", scope="agent:alpha", template="work")
    govern("check", agent="alpha", resource="operation:files:call")
    box("", {"cpus": 1, "memoryMiB": 128}, 201)
    cid = http("/sandboxes/alpha", token=token)["id"]
    owned.append(cid)
    box("/wake")
    docker("exec", cid, "sh", "-ec", """
    mkdir -p tmp browser tools memory conversations
    echo work > report
    echo never-archive > token
    echo never-archive > session
    echo never-archive > browser/cookies
    echo never-archive > tmp/file
    echo durable > memory/note
    echo history > conversations/thread
    cp /bin/busybox tools/busybox
    dd if=/dev/urandom of=payload bs=1M count=2 2>/dev/null
    """)
    sql("""INSERT INTO tool_library(name,releases,installs) VALUES ('files','{"1":"synthetic"}','{"alpha":{}}');
    INSERT INTO scheduler_agents(agent) VALUES ('alpha');
    INSERT INTO scheduler_plans(agent,plan,task,resource,priority,trigger_kind,next_at,period_seconds)
     VALUES ('alpha','test','synthetic','',1,'time',now(),60);
    INSERT INTO scheduler_batches(agent,plan,occurrence,scheduled,available,state)
     VALUES ('alpha','test','one',now(),now(),'waiting'),('alpha','test','two',now(),now(),'done');
    INSERT INTO gov_keys(id,provider,account,sealed) VALUES ('key','test','test','never-archive');""")
    sql("""INSERT INTO scheduler_plans(agent,plan,task,resource,priority,trigger_kind,next_at,period_seconds)
         VALUES ('alpha','keep','keep','','1','event',NULL,0),
                ('alpha','blocked','blocked','operation:files:call',1,'time',now(),300),
                ('alpha','changed','changed','',1,'event',NULL,0);
        INSERT INTO scheduler_batches(agent,plan,occurrence,scheduled,available,state,attempt,operation_ref,progress)
         VALUES ('alpha','keep','a',now(),now(),'queued',0,'','pending'),
                ('alpha','keep','b',now(),now(),'waiting',1,'','waiting'),
                ('alpha','keep','c',now(),now(),'running',1,'ref1','sent'),
                ('alpha','keep','d',now(),now(),'done',1,'ref2','done'),
                ('alpha','keep','e',now(),now(),'running',1,'ref3','later completed'),
                ('alpha','keep','f',now(),now(),'verify',1,'ref4','unknown'),
                ('alpha','keep','g',now(),now(),'waiting',1,'','awaiting review')""")
    http("/recovery/manual", {}, want=401)
    first = backup("weekly")
    assert len(first) == 2
    snap = first[0]["snapshot_id"]
    delta = backup("daily")
    assert all(a["data_added"] < b["data_added"] for a, b in zip(delta, first))
    print("two independent local repositories, full and incremental writes", flush=True)
    for i, target in enumerate(repos):
        command("restic", "--no-cache", "-r", target["repo"], "-p", target["passwordFile"], "check", "--read-data")
        assert first[i]["snapshot_id"] in {s["id"] for s in backup("list", target=i)}
    assert subprocess.run(["restic", "--no-cache", "-r", repos[0]["repo"], "-p",
                           repos[1]["passwordFile"], "snapshots"], capture_output=True).returncode != 0
    # Deliberately damage every existing data pack on the SECOND disposable target.
    # A subsequent deduplicated archive must fail its independent restore.
    packs = list((root / "vault-1" / "data").glob("*/*"))
    assert packs

    def flip_packs():
        for pack in packs:
            pack.chmod(0o600)
            with pack.open("r+b") as f:
                b = f.read(1)
                f.seek(0)
                f.write(bytes([b[0] ^ 1]))
            pack.chmod(0o400)

    flip_packs()
    govern("template", name="work", rules={"tool:files": "deny", "tool:scheduler": "allow"})
    sql("UPDATE scheduler_plans SET cancelled=true,next_at=NULL WHERE plan='test'; UPDATE scheduler_batches SET state='cancelled' WHERE plan='test' AND state='waiting'; UPDATE scheduler_batches SET state='done' WHERE operation_ref='ref3'; UPDATE scheduler_batches SET state='running',attempt=2,operation_ref='ref5' WHERE occurrence='g' ")
    govern("activate", agent="alpha", enabled=False)
    wait(lambda: sql("SELECT phase FROM sandbox_holds WHERE agent='alpha'") == "failed")
    assert sql("SELECT enabled FROM gov_agents WHERE id='alpha'") == "f"
    status = subprocess.check_output([root / "zagentctl", "recovery", "status"], text=True,
                                     input=password + '\n{"agent":"alpha"}\n',
                                     env=dict(os.environ, ZAGENT_OPERATOR="admin"))
    assert json.loads(status)["data"] == "failed"
    assert docker("inspect", "-f", "{{.State.Status}}", cid) == "exited"
    docker("cp", cid + ":/workspace/report", root / "original")
    assert (root / "original").read_text().strip() == "work"
    box("/wake", want=409)
    govern("activate", 409, agent="alpha", enabled=True)
    print("corruption: stopped original retained, activation and wake blocked", flush=True)
    flip_packs()
    archive = backup("archive", agent="alpha")
    assert not docker("ps", "-aq", "--filter", "id=" + cid)
    backup("forget", 409, snapshot=archive[0]["snapshot_id"])
    backup("restore", agent="alpha", snapshot=snap)
    new = http("/sandboxes/alpha", token=token)
    owned.append(new["id"])
    assert new["status"] == "created"
    box("/wake", want=409)
    govern("activate", agent="alpha", enabled=True)
    govern("check", 403, agent="alpha", resource="operation:files:call")
    box("/wake")
    docker("exec", new["id"], "sh", "-ec", """
    test "$(cat report)" = work; test "$(cat memory/note)" = durable
    tools/busybox grep history conversations/thread
    for f in token session browser/cookies tmp/file; do test ! -e "$f"; done""")
    assert sql("SELECT state FROM scheduler_batches WHERE plan='test' ORDER BY id") == "cancelled\ndone"
    print("paused historical restore, current denial and task outcomes preserved", flush=True)
    dest = root / "recovered"
    command(root / "zagent-recovery", "-snapshot", snap, "-db", restored, "-dir", dest)
    assert (dest / "assets/settings").read_text() == "synthetic"
    image = json.loads((dest / "manifest.json").read_text())["Agents"]["alpha"]["Image"]
    docker("image", "load", "-i", dest / (image + ".image"))
    assert docker("run", "--rm", "--network", "none", image, "sh", "-c", "echo loaded") == "loaded"
    with tarfile.open(dest / "alpha.tar") as t:
        assert t.extractfile("report").read() == b"work\n"
        assert {"token", "session", "tmp/file", "browser/cookies"}.isdisjoint(t.getnames())
    assert sql("SELECT enabled FROM gov_agents WHERE id='alpha'", restored) == "f"
    assert sql("SELECT count(*) FROM scheduler_plans WHERE NOT cancelled OR next_at IS NOT NULL", restored) == "0"
    assert sql("SELECT count(*) FROM scheduler_batches", restored) == "0"
    assert sql("SELECT original->>'state' FROM recovery_batches ORDER BY id", restored).splitlines() == [
        "waiting", "done", "queued", "waiting", "running", "done", "running", "verify", "waiting"]
    assert sql("SELECT original->>'operation_ref' FROM recovery_batches WHERE id=5", restored) == "ref1"
    assert sql("SELECT releases->>'1',installs FROM tool_library WHERE name='files'", restored) == "synthetic|{}"
    for table in ("gov_keys", "gov_assignments", "oit_bindings"):
        assert sql("SELECT count(*) FROM " + table, restored) == "0"
    assert sql("SELECT count(*) FROM management_operations", restored) != "0"
    print("fresh database and directory quarantine verified on same machine", flush=True)

    def reconcile(plan="", ok=True):
        args = [root / "zagent-recovery", "-snapshot", snap, "-db", restored,
                "-current", os.environ["PGDATABASE"], "-agent", "alpha", "-plan", plan]
        result = subprocess.run(args, capture_output=True)
        assert (result.returncode == 0) == ok, (plan, result.stderr)

    # No scheduler on either database. Renew authority via the normal admin API.
    other = dict(os.environ, PGDATABASE=restored, ZAGENT_PORT="18853")
    del other["ZAGENT_SOCKET"], other["ZAGENT_BACKUP_CONFIG"]
    processes.append(subprocess.Popen([root / "zagent"], env=other))
    api = partial(request, port=18853)
    wait(lambda: api("/status", want=401) is None)
    admin = api("/sessions", {"operator": "admin", "password": password})["token"]
    activate = {"agent": "alpha", "enabled": True}
    api("/governance/activate", activate, admin, 409)
    reconcile("keep", False)
    reconcile()
    api("/governance/activate", activate, admin)
    assert sql("select count(*) from scheduler_plans", restored) == "0"
    reconcile("keep", False)
    api("/governance/template", {"name": "reviewed", "rules": {"tool:scheduler": "allow",
                                                               "tool:files": "allow"}}, admin)
    api("/governance/assign", {"scope": "agent:alpha", "template": "reviewed"}, admin)
    reconcile("test", False)
    reconcile("blocked", False)
    sql("""INSERT INTO scheduler_batches(agent,plan,occurrence,scheduled,available,state)
           VALUES ('alpha','changed','after-snapshot',now(),now(),'done')""")
    reconcile("changed", False)
    reconcile("keep")
    reconcile("keep", False)
    assert sql("select plan from scheduler_plans", restored) == "keep"
    assert sql("select id,state,attempt,operation_ref from scheduler_batches order by id", restored).splitlines() == [
        "3|queued|1|", "4|waiting|2|", "5|verify|2|ref1", "6|done|2|ref2", "7|done|2|ref3",
        "8|verify|2|ref4", "9|verify|3|ref5"]
    assert sql("select count(*) from recovery_batches", restored) == "9"

    def queue(**q):
        raw = subprocess.check_output([root / "zagent-scheduler", "-control", "alpha"],
                                      input=json.dumps(q), text=True, env=other)
        return json.loads(raw)

    assert queue(action="resume", id=4, attempt=1)["code"] == 409
    for event in ("d", "e"):
        assert queue(action="signal", kind="event", plan="keep", event=event)["code"] == 409
    assert queue(action="resume", id=9, attempt=1)["code"] == 409
    for batch, ref in ((5, "ref1"), (8, "ref4"), (9, "ref5")):
        check = queue(action="claim")["data"]
        assert (check["ID"], check["State"], check["Reference"]) == (batch, "checking", ref)
        assert queue(action="submit", id=batch, attempt=check["Attempt"], reference=ref)["code"] != 200
        assert queue(action="unresolved", id=batch, attempt=check["Attempt"], evidence="pending")["code"] == 200
    work = queue(action="claim")["data"]
    assert (work["ID"], work["State"]) == (3, "running")
    assert queue(action="done", id=3, attempt=work["Attempt"])["code"] == 200
    assert queue(action="claim") == {"code": 200}
    assert sql("select state from scheduler_batches where id=4", restored) == "waiting"
    print("quarantine, reauthorization, waiting, verify, cancellation and no replay OK", flush=True)
    govern("activate", agent="alpha", enabled=False)
    wait(lambda: sql("SELECT phase FROM sandbox_holds WHERE agent='alpha'") == "archived")
    backup("restore", agent="alpha", snapshot=snap)
    owned.append(http("/sandboxes/alpha", token=token)["id"])
    backup("destroy", agent="alpha")
    assert sql("SELECT count(*) FROM gov_agents WHERE id='alpha'") == "1"
    impact = backup("impact", agent="alpha")
    assert impact["Batches"] == 10
    backup("delete", 409, agent="alpha", confirm="wrong")
    backup("delete", agent="alpha", confirm=impact["Confirm"])
    assert sql("SELECT count(*) FROM gov_agents WHERE id='alpha'") == "0"
    govern("create", 409, kind="user", id="alpha")
    assert sql("SELECT count(*) FROM recovery_log WHERE kind='archive'") == "2"
    print("destroy retained identity; impact, confirmation, retained audit and archive OK")


if __name__ == "__main__":
    assert not docker("ps", "-aq", "--filter", "label=com.zagent.agent")
    suffix = secrets.token_hex(8)
    db, restored = "test_" + suffix, "za_restore_" + suffix
    command("createdb", db)
    os.environ["PGDATABASE"] = db
    processes, owned = [], []
    try:
        with tempfile.TemporaryDirectory() as root:
            run(Path(root), restored, processes, owned)
    finally:
        for proc in processes:
            proc.terminate()
            proc.wait(timeout=20)
        remaining = set(docker("ps", "-aq", "--no-trunc").splitlines()) & set(owned)
        if remaining:
            docker("rm", "-fv", *remaining)
        command("dropdb", db)
        command("dropdb", "--if-exists", restored)
