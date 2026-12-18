package recovery

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/internal/scheduler"
	"github.com/hansonyu183/zagent/internal/toolkit"
	"github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { oittest.Run(m) }

func recoveryFixture(t *testing.T, ctx context.Context) (func(error), func(string) *pgxpool.Pool) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pool := func(database string) *pgxpool.Pool {
		db, err := pgxpool.New(ctx, "dbname="+database)
		check(err)
		t.Cleanup(db.Close)
		return db
	}
	return check, pool
}

func TestOITRecovery(t *testing.T) {
	name := os.Getenv("ZA39_DATABASE")
	if name == "" {
		t.Skip("run tests/oit/identity.sh recovery")
	}
	ctx := context.Background()
	check, pool := recoveryFixture(t, ctx)
	execSQL := func(db *pgxpool.Pool, sql string) {
		t.Helper()
		_, err := db.Exec(ctx, sql)
		check(err)
	}
	expect := func(db *pgxpool.Pool, sql string) {
		t.Helper()
		var ok bool
		check(db.QueryRow(ctx, sql).Scan(&ok))
		if !ok {
			t.Fatal(sql)
		}
	}
	keys := map[*pgxpool.Pool]string{}
	directory := func(db *pgxpool.Pool) governance.Directory {
		key := make([]byte, 32)
		rand.Read(key)
		keys[db] = fmt.Sprintf("%x", key)
		s, err := oit.NewToolService(ctx, db, oittest.Server, key, oittest.CallerKey)
		check(err)
		return governance.Directory{Identities: s}
	}
	activate := func(db *pgxpool.Pool, d governance.Directory, agent string) error {
		return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			enabled := true
			_, err := d.Activate(ctx, tx, governance.Activation{Agent: agent, Enabled: &enabled})
			return err
		})
	}
	bind := func(d governance.Directory, b oit.Binding) {
		c := oittest.LoginAs(t, b.Ledger, b.Operator)
		check(d.Identities.Connect(ctx, b, c.Token))
		check(d.Identities.Authorize(ctx, b, c.Token, c.CSRF))
	}
	// Launch the production tool executable, keeping the two tool keys out
	// of the recovery and queue environment.
	startTool := func(db *pgxpool.Pool) string {
		dir := os.Getenv("ZA39_BIN")
		socket := filepath.Join(dir, fmt.Sprintf("%d.sock", len(keys)))
		cmd := exec.Command(filepath.Join(dir, "ab-check"))
		cmd.Env = append(os.Environ(), "PGDATABASE="+db.Config().ConnConfig.Database, "OIT_URL="+oittest.Server, "OIT_DELEGATION_KEY="+oittest.CallerKey, "ZAGENT_OIT_SEAL_KEY="+keys[db], "ZAGENT_AB_SOCKET="+socket)
		check(cmd.Start())
		t.Cleanup(func() { cmd.Process.Signal(os.Interrupt); check(cmd.Wait()) })
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(socket); err == nil {
				return socket
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("tool socket unavailable")
		return ""
	}
	register := func(db *pgxpool.Pool) {
		execSQL(db, `INSERT INTO recovery_ab_targets
 SELECT instance,agent,plan,id,original->>'occurrence',2,'west','worker','AB-1'
 FROM recovery_source JOIN recovery_batches USING(snapshot) WHERE agent='buyer' AND plan='receipt'`)
	}
	isolated := func(db *pgxpool.Pool) {
		expect(db, `SELECT released_at IS NULL AND NOT EXISTS(SELECT FROM scheduler_batches) AND NOT EXISTS(SELECT FROM scheduler_plans)
 FROM recovery_plans WHERE agent='buyer' AND plan='receipt'`)
	}
	src := pool(name)
	execSQL(src, sandbox.Schema+governance.Schema+toolkit.Schema+scheduler.Schema+schema)
	before := directory(src)
	valid := oit.Binding{Agent: "buyer", Identity: oit.Identity{Ledger: "west", Operator: "worker"}}
	former := oit.Binding{Agent: "former", Identity: oit.Identity{Ledger: "east", Operator: "worker"}}
	stopped := map[oit.Binding]oit.StopReason{
		former: oit.Revoked,
		{Agent: "paused", Identity: oit.Identity{Ledger: "east", Operator: "manager"}}:  oit.Disabled,
		{Agent: "removed", Identity: oit.Identity{Ledger: "west", Operator: "manager"}}: oit.Unbound,
	}
	create := func(b oit.Binding) {
		check(pgx.BeginFunc(ctx, src, func(tx pgx.Tx) error {
			_, err := before.Create(ctx, tx, governance.Agent{ID: b.Agent, Department: "sales", Kind: oit.User, Ledger: b.Ledger, Operator: b.Operator})
			return err
		}))
		bind(before, b)
		check(activate(src, before, b.Agent))
	}
	create(valid)
	for b := range stopped {
		create(b)
	}
	const policy = `INSERT INTO gov_templates VALUES('read','{"tool:scheduler":"allow","tool:oit":"allow"}');
 INSERT INTO gov_assignments VALUES('agent:buyer','read');`
	execSQL(src, policy+`
 INSERT INTO scheduler_agents(agent) SELECT id FROM gov_agents;
 INSERT INTO scheduler_plans(agent,plan,task,resource,priority,trigger_kind,period_seconds)
 SELECT id,'receipt','AB-1','tool:oit',1,'event',0 FROM gov_agents;
 INSERT INTO scheduler_batches(agent,plan,occurrence,scheduled,available)
 SELECT id,'receipt','first',now(),now() FROM gov_agents;`)
	grants := pool(name + "_grants")
	expect(grants, "SELECT count(*)=4 FROM oit_delegation.binding WHERE revoked_at IS NULL")
	dir := t.TempDir()
	t.Setenv("PGDATABASE", name)
	check((&Service{DB: src}).dump(ctx, dir))
	data, err := os.ReadFile(filepath.Join(dir, "platform.dump"))
	check(err)
	snapshot := fmt.Sprintf("%x", sha256.Sum256(data))
	// A live grant cannot stand in for current business access.
	east := pool(name + "_east")
	execSQL(east, "UPDATE isolated.mup_role_priv SET actions='' WHERE priv_obj_id='v_ab'")
	active, err := before.Identities.GrantStatus(ctx, former)
	check(err)
	denied, err := before.Identities.Receipts(ctx, oit.Request{Agent: former.Agent}, "AB-1")
	if active != "active" || !errors.Is(err, oit.ErrDenied) || len(denied) != 0 {
		t.Fatal("active grant bypassed withdrawn AB permission")
	}
	t.Log("active grant, AB read denied by current business permission")
	for b, reason := range stopped {
		check(before.Identities.Stop(ctx, b, reason))
	}
	restore := func(target string) *pgxpool.Pool {
		check(restoreDatabase(ctx, snapshot, dir, target))
		t.Cleanup(func() { execSQL(src, "DROP DATABASE "+pgx.Identifier{target}.Sanitize()) })
		return pool(target)
	}
	target := "za_restore_" + name
	dst := restore(target)
	expect(dst, `SELECT NOT EXISTS(SELECT FROM oit_bindings) AND NOT EXISTS(SELECT FROM gov_assignments)
 AND NOT EXISTS(SELECT FROM gov_agents WHERE enabled OR ledger IS NOT NULL)
 AND (SELECT count(*) FROM recovery_batches WHERE original->>'state'='queued')=4`)
	after := directory(dst)
	reconcile := func(agent, plan string) error { return Reconcile(ctx, target, name, snapshot, agent, plan) }
	for b, reason := range stopped {
		var inactive bool
		check(src.QueryRow(ctx, "SELECT state=$2 AND sealed IS NULL AND NOT grant_requested FROM oit_bindings WHERE agent=$1", b.Agent, reason).Scan(&inactive))
		if !inactive {
			t.Fatalf("current binding not %s", reason)
		}
		state, err := after.Identities.GrantStatus(ctx, b)
		check(err)
		if state != "revoked" || reconcile(b.Agent, "") != Conflict || activate(dst, after, b.Agent) != governance.Forbidden || reconcile(b.Agent, "receipt") != Conflict {
			t.Fatalf("%s escaped quarantine", reason)
		}
		rows, err := after.Identities.Receipts(ctx, oit.Request{Agent: b.Agent, Ledgers: []string{b.Ledger}}, "AB-1")
		if !errors.Is(err, pgx.ErrNoRows) || len(rows) != 0 {
			t.Fatal("restored tool did not reject missing binding")
		}
		t.Log(reason, "issuer revoked, identity, activation and plan refused")
	}
	associate := func(db *pgxpool.Pool, d governance.Directory) {
		check(pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			_, err := d.Associate(ctx, tx, governance.Association{Agent: valid.Agent, Ledger: valid.Ledger, Operator: valid.Operator})
			return err
		}))
		if activate(db, d, valid.Agent) != governance.Forbidden {
			t.Fatal("reservation enabled without binding")
		}
	}
	check(reconcile(valid.Agent, ""))
	associate(dst, after)
	bind(after, valid)
	check(activate(dst, after, valid.Agent))
	if reconcile(valid.Agent, "receipt") != Conflict {
		t.Fatal("historical policy reused")
	}
	execSQL(dst, policy)
	expect(dst, "SELECT NOT EXISTS(SELECT FROM scheduler_plans) AND NOT EXISTS(SELECT FROM scheduler_batches)")
	claim := func(db *pgxpool.Pool) any {
		reply := (scheduler.Queue{DB: db}).Handle(ctx, valid.Agent, false, []byte(`{"action":"claim"}`))
		if reply.Code != 200 {
			t.Fatalf("claim code %d", reply.Code)
		}
		return reply.Data
	}
	if claim(dst) != nil {
		t.Fatal("activation dispatched historical work")
	}
	west := pool(name + "_west")
	amount := oittest.ReceiptAmount(t, valid.Ledger, west)
	rows, err := after.Identities.Receipts(ctx, oit.Request{Agent: valid.Agent}, "AB-1")
	check(err)
	if len(rows) != 1 || rows[0].Source != valid.Identity || rows[0].NativeAmount != amount {
		t.Fatal("independent receipt mismatch")
	}
	socket := startTool(dst)
	t.Setenv("ZAGENT_AB_SOCKET", socket)
	refuse := func() {
		if reconcile(valid.Agent, "receipt") != Conflict {
			t.Fatal("unverified plan released")
		}
		isolated(dst)
	}
	refuse()
	register(dst)
	for _, field := range []string{"attempt=3", "plan='other'", "occurrence='wrong'", "operator='manager'", "ledger='east'", "number='missing'", "instance=gen_random_uuid()"} {
		execSQL(dst, "UPDATE recovery_ab_targets SET "+field)
		refuse()
		execSQL(dst, "DELETE FROM recovery_ab_targets")
		register(dst)
	}
	t.Setenv("ZAGENT_AB_SOCKET", "")
	refuse()
	t.Setenv("ZAGENT_AB_SOCKET", socket)
	execSQL(src, "UPDATE scheduler_batches SET state='unexpected' WHERE agent='buyer'")
	refuse()
	execSQL(src, "UPDATE scheduler_batches SET state='queued' WHERE agent='buyer'")
	execSQL(west, "UPDATE isolated.mup_role_priv SET actions=''")
	refuse()
	execSQL(west, "UPDATE isolated.mup_role_priv SET actions='A'")
	check(reconcile(valid.Agent, "receipt"))
	t.Setenv("ZAGENT_AB_SOCKET", "")
	if claim(dst) != nil {
		t.Fatal("tool outage did not block claim")
	}
	t.Setenv("ZAGENT_AB_SOCKET", socket)
	execSQL(west, "UPDATE isolated.mup_role_priv SET actions=''")
	if claim(dst) != nil {
		t.Fatal("claim ignored business denial")
	}
	expect(dst, "SELECT state='queued' AND attempt=1 FROM scheduler_batches")
	execSQL(west, "UPDATE isolated.mup_role_priv SET actions='A'")
	t.Log("missing or mismatched targets, scope withdrawal at release and claim refused")
	batch, ok := claim(dst).(scheduler.Batch)
	if !ok || batch.Task != "AB-1" || batch.State != "running" || batch.Attempt != 2 {
		t.Fatal("expected one released batch")
	}
	expect(dst, `SELECT count(*)=1 AND bool_and(b.agent='buyer' AND b.state='running' AND h.id IS NOT NULL)
 FROM scheduler_batches b LEFT JOIN recovery_batches h USING(agent,plan,id)`)
	expect(dst, "SELECT count(*)=3 FROM sandbox_holds WHERE phase='quarantined'")
	expect(grants, "SELECT count(*) FILTER(WHERE revoked_at IS NOT NULL)=3 AND count(*) FILTER(WHERE revoked_at IS NULL AND client='buyer')=1 FROM oit_delegation.binding")
	q := scheduler.Queue{DB: dst}
	if reply := q.Handle(ctx, valid.Agent, true, []byte(`{"action":"signal","kind":"event","plan":"receipt","event":"unreviewed"}`)); reply.Code != 409 {
		t.Fatal("new unreviewed event admitted")
	}
	if reply := q.Handle(ctx, valid.Agent, false, []byte(fmt.Sprintf(`{"action":"network","id":%d,"attempt":2}`, batch.ID))); reply.Code != 200 {
		t.Fatal("retry setup failed")
	}
	execSQL(dst, "UPDATE scheduler_batches SET available=now()")
	if claim(dst) != nil {
		t.Fatal("previous attempt target reused")
	}
	expect(dst, "SELECT state='queued' AND attempt=2 FROM scheduler_batches")
	t.Log("activation and policy alone released nothing; west API, ledger and tool agree; one reconciled original batch claimed")

	// Prepare two new imports with the same snapshot and live offline grants.
	prepare := func(suffix string) (*pgxpool.Pool, string) {
		dbName := target + suffix
		db := restore(dbName)
		d := directory(db)
		check(Reconcile(ctx, dbName, name, snapshot, valid.Agent, ""))
		associate(db, d)
		bind(d, valid)
		check(activate(db, d, valid.Agent))
		execSQL(db, policy)
		register(db)
		return db, startTool(db)
	}
	pending, pendingSocket := prepare("_pending")
	if Reconcile(ctx, target+"_pending", name, snapshot, valid.Agent, "receipt") != Conflict {
		t.Fatal("another restore's tool accepted")
	}
	isolated(pending)
	t.Setenv("ZAGENT_AB_SOCKET", pendingSocket)
	check(Reconcile(ctx, target+"_pending", name, snapshot, valid.Agent, "receipt"))
	blocked, blockedSocket := prepare("_blocked")
	oittest.RevokeAtIssuer(t, valid.Ledger, valid.Agent, valid.Operator)
	if claim(pending) != nil {
		t.Fatal("post-release revocation bypassed")
	}
	expect(pending, "SELECT state='queued' AND attempt=1 AND expires IS NULL FROM scheduler_batches")
	t.Setenv("ZAGENT_AB_SOCKET", blockedSocket)
	if Reconcile(ctx, target+"_blocked", name, snapshot, valid.Agent, "receipt") != Conflict {
		t.Fatal("upstream revoke bypassed")
	}
	isolated(blocked)
	t.Log("same-snapshot cross-restore refused; upstream revoke prevented both release and pending claim")
	state, err := before.Identities.GrantStatus(ctx, valid)
	check(err)
	if state != "revoked" {
		t.Fatal("issuer still active")
	}
	expect(grants, "SELECT revoked_at IS NOT NULL FROM oit_delegation.binding WHERE client='buyer'")
	for _, db := range []*pgxpool.Pool{src, dst, pending, blocked} {
		expect(db, "SELECT state='active' AND sealed IS NOT NULL FROM oit_bindings WHERE agent='buyer'")
	}
	for _, d := range []governance.Directory{before, after} {
		rows, err := d.Identities.Receipts(ctx, oit.Request{Agent: valid.Agent}, "AB-1")
		if !errors.Is(err, oit.ErrOffline) || len(rows) != 0 {
			t.Fatal("revoked offline credential returned data")
		}
	}
	t.Log("issuer revoked, current and restored local bindings active, both sealed grants rejected")

	stale := target + "_stale"
	second := restore(stale)
	online := directory(second)
	check(Reconcile(ctx, stale, name, snapshot, valid.Agent, ""))
	associate(second, online)
	c := oittest.LoginAs(t, valid.Ledger, valid.Operator)
	check(online.Identities.Connect(ctx, valid, c.Token))
	check(activate(second, online, valid.Agent))
	execSQL(second, policy)
	expect(second, "SELECT state='active' AND sealed IS NULL FROM oit_bindings WHERE agent='buyer'")
	rows, err = online.Identities.Receipts(ctx, oit.Request{Agent: valid.Agent}, "AB-1")
	if !errors.Is(err, oit.ErrOffline) || len(rows) != 0 {
		t.Fatal("online-only binding authorized offline read")
	}
	t.Log("identity accepted, online-only binding active, offline read refused")
	register(second)
	t.Setenv("ZAGENT_AB_SOCKET", startTool(second))
	if Reconcile(ctx, stale, name, snapshot, valid.Agent, "receipt") != Conflict {
		t.Fatal("online-only plan released")
	}
	isolated(second)
	// The trusted tool reconciles the revoked grant before the operator
	// freezes the authority database. Recovery itself has no issuer keys.
	check(before.Identities.Stop(ctx, valid, oit.Revoked))
	if Reconcile(ctx, stale, name, snapshot, valid.Agent, "receipt") != Conflict {
		t.Fatal("released after issuer reconciliation")
	}
	isolated(second)
	t.Log("after trusted Stop, plan refused and batch remains isolated")
}
