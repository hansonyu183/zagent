package management_test

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Drive B2 from the trusted side with real session proofs supplied by the isolated test.
func TestConnect(t *testing.T) {
	if os.Getenv("ZA41_WORKER") == "" {
		t.Skip("run tests/management/run.sh")
	}
	ctx := context.Background()
	// A personal sandbox needs only the binding. Offline reads also need a grant.
	csrf := os.Getenv("ZA46_CSRF")
	var service *oit.Service
	if csrf != "" {
		service = toolService(t)
	} else {
		var err error
		service, err = oit.New(ctx, bindingDB(t), "http://127.0.0.1:18737", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	user := oit.Binding{Agent: "alice", Identity: oit.Identity{Ledger: "trial", Operator: "worker"}}
	bot := oit.Binding{Agent: "bot", Identity: oit.Identity{Ledger: "trial", Operator: "manager"}}
	if service.Connect(ctx, bot, os.Getenv("ZA41_WORKER")) == nil {
		t.Fatal("accepted owner's session")
	}
	bindings := map[oit.Binding]string{user: os.Getenv("ZA41_WORKER"), bot: os.Getenv("ZA41_MANAGER")}
	if peer := os.Getenv("ZA46_PEER"); peer != "" {
		bindings[oit.Binding{Agent: "bob", Identity: oit.Identity{Ledger: "trial", Operator: "peer"}}] = peer
	}
	for b, token := range bindings {
		if err := service.Connect(ctx, b, token); err != nil {
			t.Fatal(err)
		}
	}
	if csrf != "" {
		if err := service.Authorize(ctx, user, os.Getenv("ZA41_WORKER"), csrf); err != nil {
			t.Fatal(err)
		}
	}
}

func bindingDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	db, err := pgxpool.New(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func toolService(t *testing.T) *oit.Service {
	t.Helper()
	caller, err := os.ReadFile(os.Getenv("BIN") + "/caller")
	if err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(os.Getenv("BIN") + "/seal")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "http://127.0.0.1:18737"
	if value, ok := os.LookupEnv("ZA46_OIT_PORT"); ok {
		port, err := strconv.ParseUint(value, 10, 16)
		if err != nil || port == 0 {
			t.Fatal("invalid AB fixture port")
		}
		endpoint = "http://127.0.0.1:" + value
	}
	service, err := oit.NewToolService(context.Background(), bindingDB(t), endpoint, key, strings.TrimSpace(string(caller)))
	if err != nil {
		t.Fatal(err)
	}
	return service
}

// Resolve only identities verified by the real OIT session endpoint.
func TestPersonalScope(t *testing.T) {
	if os.Getenv("ZA46_PEER") == "" {
		t.Skip("run tests/management/run.sh scope")
	}
	ctx := context.Background()
	db := bindingDB(t)
	service, err := oit.New(ctx, db, "http://127.0.0.1:18737", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	proofs := map[string]string{"alice": os.Getenv("ZA41_WORKER"), "bob": os.Getenv("ZA46_PEER"), "bot": os.Getenv("ZA41_MANAGER")}
	for agent := range proofs {
		for caller, token := range proofs {
			id, err := service.Organization(ctx, oit.Request{Agent: agent, Sessions: map[string]string{"trial": token}})
			if caller != agent {
				if !errors.Is(err, oit.ErrDenied) {
					t.Fatal("cross-agent identity check", err)
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			scope, err := freehandhost.ResolveSelf(ctx, db, id)
			if agent == "bot" {
				if !errors.Is(err, governance.Forbidden) || scope.Agent != "" {
					t.Fatal("dedicated identity resolved as personal")
				}
			} else if err != nil || scope.Agent != agent {
				t.Fatal("wrong personal scope", err)
			}
		}
	}
}
