package management

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	hostapi "github.com/hansonyu183/zagent/internal/endpoint"
	"github.com/hansonyu183/zagent/internal/oit"
)

// Only the host client is synthetic. Both clients authenticate independently.
func TestHistorySearch(t *testing.T) {
	db, check := personDB(t, "za44search", "")
	ctx := context.Background()
	b := oit.Binding{Agent: "alice", Identity: oit.Identity{Ledger: "trial", Operator: "worker"}}
	search := func(_ context.Context, target string, self oit.Identity, admin bool, term string) ([]hostapi.HistoryHit, error) {
		if (admin && (self != (oit.Identity{}) || target != "bob")) || (!admin && (self != b.Identity || target != b.Agent)) {
			t.Error("wrong host scope")
			return nil, errReaderUnavailable
		}
		switch term {
		case "private-keyword":
			return []hostapi.HistoryHit{{MessageID: "message-one", Conversation: "channel-thread", Turn: 3}}, nil
		case "empty":
			return nil, nil
		default:
			return nil, errReaderUnavailable
		}
	}
	mux := http.NewServeMux()
	check(Register(mux, db, "fixture", nil, search))
	bindPerson(t, db, b, check)
	mux.Handle("/", http.FileServer(http.Dir("../../web/dist")))
	server := httptest.NewServer(mux)
	defer server.Close()
	cmd := exec.Command("node", "../../web/search-test.mjs", server.URL, os.Getenv("ZA44_CLI"))
	cmd.Stderr = os.Stderr
	raw, err := cmd.Output()
	check(err)
	pairs := strings.Fields(string(raw))
	if len(pairs) != 15 {
		t.Fatal("missing audit pairs")
	}
	for i := 0; i < len(pairs); i += 3 {
		check(db.QueryRow(ctx, `SELECT 1 FROM management_operations w JOIN management_operations c USING(actor,action,code,status)
 WHERE w.id=$1 AND c.id=$2 AND w.id<>c.id AND code::text=$3 AND action='POST /history/{agent}/search'
 AND actor ~ '^[0-9a-f]{64}$' AND status ~ '^[0-9a-f]{64}$'`, pairs[i], pairs[i+1], pairs[i+2]).Scan(nil))
	}
}
