"""Historical ownership at the recovery boundary, not a handover workflow."""
import json
import os
import subprocess

from isolated import command, isolated, management, repositories, sql


def run(root):
    (root / "assets").mkdir()
    repositories(root, [(str(root / "repo"), root / "key")])
    queue = root / "zagent-scheduler"
    command("go", "build", "-o", queue, "./cmd/zagent-scheduler")
    current = os.environ["PGDATABASE"]
    restored = "za_restore_owner"
    agents = ("changed", "late", "stable")

    def dispatch(db, agent, action, **fields):
        raw = subprocess.check_output([queue, "-control", agent], env=dict(os.environ, PGDATABASE=db),
                                      input=json.dumps(dict(action=action, **fields)), text=True)
        return json.loads(raw)

    def authorize(api, targets):
        api("/governance/template", dict(name="schedule", rules={"tool:scheduler": "allow"}))
        for agent in targets:
            api("/governance/activate", dict(agent=agent, enabled=True))
            api("/governance/assign", dict(scope="agent:" + agent, template="schedule"))

    with management(root) as api:
        for owner in ("former", "successor"):
            api("/governance/create", dict(kind="user", id=owner))
        for agent in agents:
            api("/governance/create", dict(kind="dedicated", id=agent, department="sales", owner="former"))
        authorize(api, agents)
        for agent in agents:
            assert dispatch(current, agent, "plan", plan="work", task="synthetic")["code"] == 200
            assert dispatch(current, agent, "tick") == {"code": 200, "data": True}
        snapshot = api("/recovery/manual", {})[0]["snapshot_id"]

    # No transfer API yet. Change only the synthetic source owner between frozen reads.
    def change(agent):
        sql(f"UPDATE gov_agents SET owner_id='successor' WHERE id='{agent}' AND owner_id='former'")
        assert sql(f"SELECT owner_id,enabled FROM gov_agents WHERE id='{agent}'") == "successor|t"

    change("changed")
    recover = [root / "zagent-recovery", "-snapshot", snapshot, "-db", restored]
    command(*recover, "-dir", root / "restored")

    def reconcile(agent, plan="", allowed=True):
        result = subprocess.run([*recover, "-current", current, "-agent", agent, "-plan", plan],
                                capture_output=True, text=True)
        if allowed:
            result.check_returncode()
        else:
            assert result.returncode == 1 and "reconciliation refused" in result.stderr

    assert sql("""SELECT count(*) FROM recovery_identities i JOIN recovery_batches b USING(snapshot,agent)
        JOIN sandbox_holds h USING(agent) WHERE i.original->>'owner_id'='former' AND checked_at IS NULL
        AND h.phase='quarantined' AND b.original->>'state'='queued'""", restored) == "3"
    with management(root, PGDATABASE=restored, ZAGENT_BACKUP_CONFIG="", ZAGENT_SOCKET="") as api:
        reconcile("changed", allowed=False)
        api("/governance/activate", dict(agent="changed", enabled=True), want=409)
        reconcile("late")
        reconcile("stable")
        authorize(api, ("late", "stable"))
        change("late")
        assert sql("SELECT count(*) FROM scheduler_plans", restored) == "0"
        for agent in ("changed", "late"):
            reconcile(agent, "work", allowed=False)
            assert dispatch(restored, agent, "tick") == {"code": 200}
        assert dispatch(restored, "changed", "claim") == {"code": 403}
        assert dispatch(restored, "late", "claim") == {"code": 200}
        assert sql("""SELECT enabled,phase,checked_at IS NULL FROM gov_agents a
            JOIN sandbox_holds h ON h.agent=a.id JOIN recovery_identities i USING(agent)
            WHERE a.id='changed'""", restored) == "f|quarantined|t"
        assert sql("""SELECT count(*) FROM recovery_plans WHERE released_at IS NULL""", restored) == "3"
        assert sql("SELECT count(*) FROM scheduler_plans", restored) == "0"
        assert sql("SELECT count(*) FROM scheduler_batches", restored) == "0"
        print("Changed owner refused before identity and again at plan release; no online plans or batches")

        reconcile("stable", "work")
        claim = dispatch(restored, "stable", "claim")["data"]
        original = sql("SELECT id FROM recovery_batches WHERE agent='stable'", restored)
        assert (claim["ID"], claim["Attempt"], claim["State"]) == (int(original), 2, "running")
        assert sql("SELECT agent FROM recovery_plans WHERE released_at IS NOT NULL", restored) == "stable"
        assert sql("SELECT agent,id,state,attempt FROM scheduler_batches", restored) == f"stable|{original}|running|2"
        print("Unchanged owner: only the original stable batch claimed", original, "attempt 2")


if __name__ == "__main__":
    isolated(run)
