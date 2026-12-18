package management

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const schema = `CREATE TABLE IF NOT EXISTS management_operations (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 at timestamptz NOT NULL DEFAULT now(),
 actor text NOT NULL,
 action text NOT NULL,
 code integer NOT NULL,
 status text NOT NULL
)`

type operation struct {
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
	Actor  string    `json:"actor"`
	Action string    `json:"action"`
	Code   int       `json:"code"`
	Status string    `json:"status"`
}

func (s *service) record(w http.ResponseWriter, r *http.Request, user session, code int, status string) bool {
	id, err := insertOperation(s.db, r, user, code, status)
	if err != nil {
		w.WriteHeader(503)
		return false
	}
	w.Header().Set("X-Operation-ID", id)
	if code >= 400 || code == 204 {
		w.WriteHeader(code)
		return false
	}
	return true
}

func (s *service) read(ctx context.Context, id string) (operation, error) {
	var o operation
	err := s.db.QueryRow(ctx, `SELECT id::text,at,actor,action,code,status FROM management_operations WHERE id::text=$1`, id).Scan(&o.ID, &o.At, &o.Actor, &o.Action, &o.Code, &o.Status)
	return o, err
}

func (s *service) history(w http.ResponseWriter, r *http.Request, _ session) {
	id := r.PathValue("id")
	o, err := s.read(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		w.WriteHeader(404)
		return
	}
	if err != nil {
		w.WriteHeader(503)
		return
	}
	if r.Pattern == "GET /operations/{id}" {
		reply(w, o)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	for {
		data, _ := json.Marshal(o)
		fmt.Fprintf(w, "event: operation\ndata: %s\n\n", data)
		if http.NewResponseController(w).Flush() != nil || o.Code != 0 {
			return
		}
		select {
		case <-deadline.C:
			return
		case <-r.Context().Done():
			return
		case <-time.After(time.Second):
		}
		o, err = s.read(r.Context(), id)
		if err != nil {
			return
		}
	}
}

type operationDB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func insertOperation(db operationDB, r *http.Request, user session, code int, status string) (string, error) {
	action := r.Pattern
	if action == "/sandboxes/" {
		agent, verb, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, action), "/")
		action = fmt.Sprintf("%s /sandboxes/%x", r.Method, sha256.Sum256([]byte(agent)))
		switch verb {
		case "start", "stop", "restart", "logs", "policy", "wake", "rebuild":
			action += "/" + verb
		default:
			if target, ok := strings.CutPrefix(verb, "clone/"); ok {
				action += fmt.Sprintf("/clone/%x", sha256.Sum256([]byte(target)))
			}
		}
	}
	return logOperation(r.Context(), db, user, action, code, status)
}

func logOperation(ctx context.Context, db operationDB, user session, action string, code int, status string) (string, error) {
	actor := "anonymous"
	if user.operator != "" {
		actor = fmt.Sprintf("%x", sha256.Sum256([]byte(user.ledger+"\x00"+user.operator)))
	}
	var id string
	err := db.QueryRow(ctx, `INSERT INTO management_operations(actor,action,code,status)
 VALUES($1,$2,$3,$4) RETURNING id::text`, actor, action, code, status).Scan(&id)
	return id, err
}
