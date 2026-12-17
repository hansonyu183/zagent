package management

import (
	"context"
	"errors"
	"net/http"
	"os"

	"github.com/hansonyu183/zagent/internal/recovery"
)

func (s *service) backups(mux *http.ServeMux) error {
	path := os.Getenv("ZAGENT_BACKUP_CONFIG")
	if path == "" {
		return nil
	}
	b, err := recovery.Load(path, s.db)
	if err != nil {
		return err
	}
	if err = b.Setup(context.Background()); err != nil {
		return err
	}
	s.backup = b
	mux.HandleFunc("GET /recovery.yaml", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "contracts/recovery.yaml") })
	for _, action := range []string{"manual", "daily", "weekly", "monthly", "list", "status", "forget", "handover", "before", "restore", "archive", "destroy", "impact", "delete", "tick"} {
		mux.HandleFunc("POST /recovery/"+action, s.protected(func(w http.ResponseWriter, r *http.Request, u session) {
			var q recovery.Request
			if !decodeJSON(w, r, 4096, &q) {
				s.record(w, r, u, 400, "")
				return
			}
			if !s.record(w, r, u, 0, "") {
				return
			}
			value, err := b.Run(r.Context(), action, q)
			code := 200
			switch {
			case errors.Is(err, recovery.Invalid):
				code = 400
			case errors.Is(err, recovery.Conflict):
				code = 409
			case err != nil:
				code = 503
			}
			_, err = s.db.Exec(context.WithoutCancel(r.Context()), "UPDATE management_operations SET code=$2 WHERE id=$1", w.Header().Get("X-Operation-ID"), code)
			if err != nil {
				w.WriteHeader(503)
				return
			}
			if code != 200 {
				w.WriteHeader(code)
				return
			}
			reply(w, value)
		}))
	}
	go b.Watch(context.Background())
	return nil
}
