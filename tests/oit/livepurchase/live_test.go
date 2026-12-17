package livepurchase

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/oit"
	oittest "github.com/hansonyu183/zagent/tests/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestLivePurchase(t *testing.T) {
	if os.Getenv("ZA45_ACTION_TEST") == "" {
		t.Skip("run tests/oit/purchase_live.py")
	}
	dir := os.Getenv("PGHOST")
	if !filepath.IsAbs(dir) || dir != os.Getenv("ZA45_ACTION_TEST") || os.Getenv("PGDATABASE") != "za45action" {
		t.Fatal("private disposable cluster required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, "")
	must(err)
	defer db.Close()
	verify := os.Getenv("ZA45_VERIFY") == "1"
	var approvals, attempts, blocked atomic.Int32
	var outage atomic.Bool
	server, err := url.Parse(oittest.Server)
	must(err)
	if server.Hostname() != "127.0.0.1" || server.Port() == "" || server.Path != "" {
		t.Fatal("expected loopback OIT")
	}
	proxy := httputil.NewSingleHostReverseProxy(server)
	proxy.ModifyResponse = func(r *http.Response) error {
		if r.Request.Method == "POST" && strings.HasSuffix(r.Request.URL.Path, "/approve") && r.StatusCode == 200 && approvals.Add(1) == 1 {
			outage.Store(verify)
			r.Body.Close()
			panic(http.ErrAbortHandler)
		}
		return nil
	}
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/approve") {
			attempts.Add(1)
		}
		if outage.Load() && strings.HasSuffix(r.URL.Path, "/aa-check") {
			blocked.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	defer relay.Close()

	file := func(name string) *os.File {
		fd, err := strconv.Atoi(os.Getenv(name))
		must(err)
		f := os.NewFile(uintptr(fd), name)
		t.Cleanup(func() { f.Close() })
		return f
	}
	tool := file("TOOL_FD")
	service := exec.CommandContext(ctx, filepath.Join(dir, "oit-tools"), "-confirm-current")
	service.Env = append(os.Environ(), "OIT_URL="+relay.URL, "OIT_AGENT_KEY="+strings.Repeat("aa", 32), "ZAGENT_OIT_SEAL_KEY="+strings.Repeat("bb", 32))
	service.Stdin, service.Stdout, service.Stderr = tool, tool, os.Stderr
	must(service.Start())
	defer func() { service.Process.Kill(); service.Wait() }()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "oit-purchase"))
	cmd.ExtraFiles = []*os.File{file("PARENT_FD"), file("CURRENT_FD")}
	cmd.Env = []string{}
	cmd.Stderr = os.Stderr
	broker, client := socketPair(t)
	cmd.Stdin, cmd.Stdout = broker, broker
	must(cmd.Start())
	broker.Close()
	defer func() { client.Close(); must(cmd.Wait()) }()
	agent := os.Getenv("ZA45_worker") != ""
	in, out := json.NewEncoder(client), json.NewDecoder(client)
	receive := func(state string) string {
		t.Helper()
		var v struct{ State, Result string }
		must(out.Decode(&v))
		if v.State != state {
			t.Fatalf("got %s want %s", v.State, state)
		}
		return v.Result
	}
	ids, err := oit.New(ctx, db, oittest.Server, nil, nil)
	must(err)
	const ledger = "aa91"
	actors := map[string]map[string]any{}
	for _, user := range []string{"worker", "manager"} {
		login := oittest.BrowserLogin(t, "oit-application-model-28", ledger, user)
		if login["code"] != float64(0) {
			t.Fatal("browser signin denied")
		}
		b := oit.Binding{Agent: user, Identity: oit.Identity{Ledger: ledger, Operator: user}}
		must(ids.Reserve(ctx, b, oit.User, true))
		must(ids.Connect(ctx, b, login["data"].(map[string]any)["token"].(string)))
		actors[user] = login
	}
	_, err = db.Exec(ctx, `INSERT INTO gov_agents(id,department,ledger,operator,enabled) VALUES ('worker','a','aa91','worker',true),('manager','a','aa91','manager',true);
 INSERT INTO gov_templates VALUES
 ('maker','{"tool:oit":"allow","operation:oit:sup.v_ab.create-from-aa":"confirm","operation:oit:sup.v_ab.edit":"confirm","operation:oit:sup.v_ab.send":"confirm","operation:oit:sup.v_ab.withdraw":"confirm","operation:oit:sup.v_ab.approve":"deny","operation:oit:sup.v_ab.unapprove":"deny"}'),
 ('review','{"tool:oit":"allow","operation:oit:sup.v_ab.approve":"confirm","operation:oit:sup.v_ab.unapprove":"confirm","operation:oit:sup.v_ab.create-from-aa":"deny","operation:oit:sup.v_ab.edit":"deny","operation:oit:sup.v_ab.send":"deny","operation:oit:sup.v_ab.withdraw":"deny"}');
 INSERT INTO gov_assignments VALUES ('agent:worker','maker'),('agent:manager','review')`)
	must(err)
	get := func(user, path string, out any) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", oittest.Server+"/api/v1/sup/v_ab/"+path, nil)
		must(err)
		req.Header.Set("X-OIT-Ledger", ledger)
		req.Header.Set("X-OIT-Client", "service")
		req.Header.Set("Authorization", "Bearer "+actors[user]["data"].(map[string]any)["token"].(string))
		resp, err := http.DefaultClient.Do(req)
		must(err)
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("read %s status %d", path, resp.StatusCode)
		}
		must(json.NewDecoder(resp.Body).Decode(out))
	}
	var preview struct{ Number string }
	get("worker", "numbering/20260131", &preview)
	var id int32
	facts := func() string {
		sql := `SELECT v.voucher_id,v.state,i.inp_num,i.ref_voucher_id,i.ref_item_id,h.amount,
 (SELECT num FROM edt_res WHERE edt_id='W' AND res_id='P1'),
 (SELECT should_out FROM sup WHERE sup_id='S1'),
 (SELECT count(*) FROM edt_io WHERE voucher_id=v.voucher_id),
 (SELECT count(*) FROM sup_io WHERE voucher_id=v.voucher_id),
 (SELECT count(*) FROM ebm_bill WHERE voucher_id=v.voucher_id),
 (SELECT count(*) FROM ebm_io WHERE voucher_id=v.voucher_id),
 (SELECT coalesce(sum(amount-finish_amount),0) FROM ebm_bill WHERE voucher_id=v.voucher_id AND bill_type='C'),
 (SELECT coalesce(sum(amount),0) FROM ebm_io WHERE voucher_id=v.voucher_id),
 (SELECT group_concat(concat(oper_type,':',oper_user_id) ORDER BY rec_id SEPARATOR ',') FROM ebs_v_oper_log WHERE voucher_id=v.voucher_id)
 FROM ebs_v v JOIN ebs_vr h USING(voucher_id) JOIN ebs_vr_item i USING(voucher_id) WHERE v.voucher_type='AB'`
		data, err := exec.CommandContext(ctx, "mysql", "--no-defaults", "-uoracle", "--socket="+filepath.Join(os.Getenv("PGHOST"), "mysql.sock"), "-N", "receipt", "-e", sql).Output()
		must(err)
		return strings.ReplaceAll(strings.TrimSpace(string(data)), "\t", "|")
	}
	logs := []string{}
	var previous string
	for i, step := range []struct{ action, user, state, log string }{
		{"create-from-aa", "worker", "A", "A"},
		{"edit", "worker", "A", "A"},
		{"send", "worker", "F", "J"}, {"withdraw", "worker", "A", "K"},
		{"send", "worker", "F", "J"},
		{"approve", "manager", "B", "B"}, {"unapprove", "manager", "A", "E"},
		{"send", "worker", "F", "J"},
		{"approve", "manager", "B", "B"}, {"unapprove", "manager", "A", "E"},
	} {
		if verify && i > 2 && step.action != "approve" {
			continue
		}
		t.Log(step.action)
		q := oit.AACheck{Phase: "permission", Action: step.action, Number: preview.Number, SourceNumber: "AA-91", SourceID: 91, SourceItemID: 1, ID: id}
		if i == 0 {
			q.Date = "20260131"
			q.Quantity = "2"
		} else {
			var post struct{ Revision string }
			get(step.user, fmt.Sprintf("%d/posting", id), &post)
			q.Baseline = post.Revision
			if step.action == "edit" {
				q.Quantity = "3"
			}
		}
		original := func(user string) map[string]any {
			return map[string]any{"Agent": user, "Ledger": ledger, "Operator": user, "Login": actors[user], "Check": q}
		}
		submit := func(user, want string) {
			t.Helper()
			var key string
			if agent {
				key = agentPurchase(t, ctx, dir, client, user, actors[user], q, want)
			} else {
				must(in.Encode(original(user)))
				key = receive("execution")
				must(os.WriteFile(filepath.Join(dir, "execution"), []byte(key), 0600))
				must(in.Encode(key))
				receive(want)
			}
			if want != "unresolved" || verify {
				var state string
				must(db.QueryRow(ctx, "SELECT state FROM management_confirmations WHERE request_key=$1", key).Scan(&state))
				if (want == "rejected" && state != "rejected") || (want != "rejected" && state != "consumed") {
					t.Fatal("wrong confirmation state")
				}
			}
		}
		recoverApproval := verify && step.action == "approve"
		if !verify && step.action == "approve" && attempts.Load() == 0 {
			if !agent {
				submit("worker", "unresolved")
			}
			submit(step.user, "rejected")
			if attempts.Load() != 0 || facts() != previous {
				t.Fatal("unauthorized or rejected approval changed receipt")
			}
		}
		if recoverApproval {
			submit(step.user, "unresolved")
			if blocked.Load() != 1 {
				t.Fatal("missing initial result check")
			}
			before := facts()
			check := func(want string) {
				verifyPurchase(t, ctx, dir, service.Env, original(step.user), want)
			}
			check("unresolved")
			if blocked.Load() != 2 {
				t.Fatal("missing recovery result check")
			}
			outage.Store(false)
			check("snapshot-matched")
			if attempts.Load() != 1 || approvals.Load() != 1 || facts() != before {
				t.Fatal("recovery changed business state")
			}
		} else {
			submit(step.user, "snapshot-matched")
		}
		var current struct {
			ID            int32
			Number, State string
			Lines         []struct {
				SourceVoucherID, SourceItemID int
				Quantity                      string
			}
		}
		get(step.user, "by-number/"+url.PathEscape(q.Number), &current)
		qty := "3.0000"
		if i == 0 {
			qty = "2.0000"
			id = current.ID
		}
		if current.ID <= 0 || current.ID != id || current.Number != q.Number || current.State != step.state || len(current.Lines) != 1 || current.Lines[0].Quantity != qty || current.Lines[0].SourceVoucherID != 91 || current.Lines[0].SourceItemID != 1 {
			t.Fatal("API receipt mismatch")
		}
		logs = append(logs, step.log+":"+step.user)
		amount := "339.00"
		effects := "12.5000|40.00|0|0|0|0|0.00|0.00"
		if step.state == "B" {
			effects = "15.5000|379.00|1|1|1|1|339.00|339.00"
		}
		got := facts()
		if i == 0 {
			amount = "226.00"
		}
		if got != strconv.Itoa(int(id))+"|"+step.state+"|"+qty+"|91|1|"+amount+"|"+effects+"|"+strings.Join(logs, ",") {
			t.Fatalf("SQL mismatch %s", got)
		}
		previous = got
		t.Log(got)
		if recoverApproval {
			return
		}
		if agent && step.action == "unapprove" {
			if attempts.Load() != 1 || approvals.Load() != 1 {
				t.Fatal("expected one lost approval without retries")
			}
			return
		}
	}
	if attempts.Load() != 2 || approvals.Load() != 2 {
		t.Fatal("expected one lost and one normal approval without retries")
	}
}
