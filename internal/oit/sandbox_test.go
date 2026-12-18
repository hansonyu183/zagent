package oit

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/tests/oit"
)

func TestSandboxAB(t *testing.T) {
	id := os.Getenv("ZA43_CONTAINER")
	if id == "" {
		t.Skip("run tests/oit/identity.sh sandbox")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	socket := os.Getenv("ZA43_SOCKET")
	owned, code := sandbox.OwnedID(ctx, socket, "buyer")
	if code != 200 || owned != id {
		t.Fatal("wrong sandbox")
	}
	db := toolDB(t)
	key := randomKey(t)
	s, err := NewToolService(ctx, db, oittest.Server, key, oittest.CallerKey)
	must(t, err)
	b := bindBuyer(t, ctx, s)
	request, stop := toolProcesses(t, db, key)
	ledger := database(t, "_west")
	step := 0
	err = sandbox.ServeClient(ctx, socket, id, []string{"/client", "run"}, func(line []byte) (any, error) {
		step++
		r := request(json.RawMessage(line))
		if r.State == "ok" {
			if len(r.Rows) != 1 {
				t.Fatal("missing receipt")
			}
			verifyReceipt(t, r.Rows[0], b.Ledger, ledger)
		}
		t.Logf("step %d: %s", step, r.State)
		// Change conditions before the client can send its next request.
		switch step {
		case 2:
			stop()
			_, old, err := s.access(ctx, Request{Agent: b.Agent}, b.Ledger, "AB")
			must(t, err)
			t.Log("management stopped, waiting for real short-token expiry")
			time.Sleep(61 * time.Second)
			if !errors.Is(s.verify(ctx, b.Identity, old), ErrDenied) {
				t.Fatal("old token survived expiry")
			}
		case 3, 4:
			action := ""
			if step == 4 {
				action = "A"
			}
			_, err := ledger.Exec(ctx, "UPDATE isolated.mup_role_priv SET actions=$1 WHERE priv_obj_id='v_ab'", action)
			must(t, err)
		case 5:
			oittest.RevokeAtIssuer(t, b.Ledger, b.Agent, b.Operator)
		}
		return r, nil
	})
	must(t, err)
	if step != 6 {
		t.Fatal("incomplete sandbox dialogue")
	}
}

func bindBuyer(t *testing.T, ctx context.Context, s *Service) Binding {
	b := Binding{"buyer", Identity{"west", "worker"}}
	c := oittest.LoginAs(t, b.Ledger, b.Operator)
	must(t, s.Reserve(ctx, b, User, true))
	must(t, s.Connect(ctx, b, c.Token))
	must(t, s.Authorize(ctx, b, c.Token, c.CSRF))
	return b
}

func TestFreehandAB(t *testing.T) {
	id := os.Getenv("ZA43_FREEHAND")
	if id == "" {
		t.Skip("run tests/oit/identity.sh freehand")
	}
	ctx := context.Background()
	db := toolDB(t)
	key := randomKey(t)
	s, err := NewToolService(ctx, db, oittest.Server, key, oittest.CallerKey)
	must(t, err)
	b := bindBuyer(t, ctx, s)
	cmd, _ := toolCommand(t, db, key, "-freehand", b.Agent)
	cmd.Env = append(cmd.Env, "ZAGENT_SOCKET="+os.Getenv("ZA43_SOCKET"))
	must(t, cmd.Start())
	t.Cleanup(func() {
		if err := exec.Command("docker", "stop", "-t", "1", id).Run(); err != nil {
			cmd.Process.Kill()
			t.Error(err)
		}
		cmd.Wait()
	})
	ledger := database(t, "_"+b.Ledger)
	turn := func(want string) {
		t.Helper()
		run := exec.Command("python3", "-B", "-m", "tests.oit.freehand", id, want)
		run.Dir = "../.."
		run.Stdout, run.Stderr = os.Stdout, os.Stderr
		must(t, run.Run())
	}
	turn(oittest.ReceiptAmount(t, b.Ledger, ledger))
	_, err = ledger.Exec(ctx, "UPDATE isolated.mup_role_priv SET actions='' WHERE priv_obj_id='v_ab'")
	must(t, err)
	turn("denied")
}
