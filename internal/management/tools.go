package management

import (
	"context"

	"net/http"

	"github.com/hansonyu183/zagent/internal/recovery"
	"github.com/hansonyu183/zagent/internal/toolkit"
)

func (s *service) tools(mux *http.ServeMux, socket, image, path string) error {
	if _, err := s.db.Exec(context.Background(), toolkit.Schema); err != nil {
		return err
	}
	mux.HandleFunc("GET /tools.yaml", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "contracts/tools.yaml") })
	l := toolkit.Library{DB: s.db, Runtime: toolkit.Runtime{Socket: socket, Image: image}, DirectoryFile: path}
	mux.HandleFunc("GET /tools/history", s.protected(func(w http.ResponseWriter, r *http.Request, u session) {
		events, err := l.History(r.Context())
		if s.record(w, r, u, toolkit.Code(err), "") {
			reply(w, events)
		}
	}))
	mux.HandleFunc("GET /tools/status/{tool}", s.protected(func(w http.ResponseWriter, r *http.Request, u session) {
		state, err := l.Status(r.Context(), r.PathValue("tool"))
		if s.record(w, r, u, toolkit.Code(err), "") {
			reply(w, state)
		}
	}))
	mux.HandleFunc("POST /tools", s.protected(func(w http.ResponseWriter, r *http.Request, u session) {
		var c toolkit.Command
		if !decodeJSON(w, r, 65536, &c) {
			s.record(w, r, u, 400, "")
			return
		}
		if s.backup != nil && c.Action == "upgrade" && s.backup.Before["upgrade"] {
			if _, err := s.backup.Run(r.Context(), "manual", recovery.Request{}); err != nil {
				s.record(w, r, u, 503, "")
				return
			}
		}
		code := toolkit.Code(l.Apply(r.Context(), c))
		if code == 200 {
			code = 204
		}
		s.record(w, r, u, code, "")
	}))
	return nil
}
