package management

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/hansonyu183/zagent/internal/recovery"
	"github.com/hansonyu183/zagent/internal/sandbox"
)

type adminKey struct{}

func (s *service) sandboxes(socket, image string) endpoint {
	handler := sandbox.Managed(s.db, socket, image, func(r *http.Request) bool {
		return r.Context().Value(adminKey{}) == true
	})
	return func(w http.ResponseWriter, r *http.Request, user session) {
		// Commit intent before contacting Docker. An interrupted operation remains unconfirmed.
		if !s.record(w, r, user, 0, "") {
			return
		}
		id := w.Header().Get("X-Operation-ID")

		res := httptest.NewRecorder()
		var backupErr error
		agent, verb, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/sandboxes/"), "/")
		if s.backup != nil && s.backup.Before["rebuild"] && r.Method == "POST" && verb == "rebuild" && sandbox.ValidAgentID(agent) {
			_, backupErr = s.backup.Run(r.Context(), "manual", recovery.Request{Agent: agent})
		}
		if backupErr != nil {
			res.WriteHeader(503)
		} else {
			handler.ServeHTTP(res, r)
		}
		var state struct{ Status string }
		if res.Code == 200 && r.Pattern == "GET /sandboxes/{agent}" {
			json.Unmarshal(res.Body.Bytes(), &state)
		}
		// A disconnected caller must not prevent recording a completed side effect.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		defer cancel()
		_, err := s.db.Exec(ctx, `UPDATE management_operations SET code=$2,status=$3 WHERE id=$1`, id, res.Code, state.Status)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", res.Header().Get("Content-Type"))
		w.WriteHeader(res.Code)
		w.Write(res.Body.Bytes())
	}
}
