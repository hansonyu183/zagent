package management

import (
	"context"
	"net/http"

	"github.com/hansonyu183/zagent/internal/memory"
)

// memory exposes the platform memory mirror to the system administrator
// only. No user or responsible-person approval is involved; owners reach
// their own memory through their agent's directives, never this endpoint,
// and other agents have no read path at all.
func (s *service) memory(mux *http.ServeMux) error {
	if _, err := s.db.Exec(context.Background(), memory.Schema); err != nil {
		return err
	}
	mux.HandleFunc("GET /memory", s.protected(func(w http.ResponseWriter, r *http.Request, u session) {
		if u.operator != "admin" || u.ledger != "" {
			s.record(w, r, u, 403, "")
			return
		}
		store := memory.Store{DB: s.db}
		var (
			entries []memory.Entry
			err     error
		)
		if keyword := r.URL.Query().Get("q"); keyword != "" {
			entries, err = store.Search(r.Context(), r.URL.Query().Get("agent"), keyword)
		} else {
			entries, err = store.List(r.Context(), r.URL.Query().Get("agent"))
		}
		if err != nil {
			s.record(w, r, u, 503, "")
			return
		}
		if entries == nil {
			entries = []memory.Entry{}
		}
		if !s.record(w, r, u, 200, "") {
			return
		}
		reply(w, map[string]any{"entries": entries})
	}))
	return nil
}
