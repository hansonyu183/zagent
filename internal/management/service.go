package management

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hansonyu183/zagent/internal/recovery"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/internal/toolkit"
	"github.com/jackc/pgx/v5/pgxpool"
)

type session struct {
	operator, ledger, proof string
	expires                 time.Time
}
type service struct {
	backup          *recovery.Service
	db              *pgxpool.Pool
	password        string
	started         time.Time
	mu              sync.Mutex
	sessions        map[string]session
	readPreferences ReadPreferences
	searchHistory   SearchHistory
	organizationSync
}

func Register(mux *http.ServeMux, db *pgxpool.Pool, password string, read ReadPreferences, search SearchHistory) error {
	s := &service{db: db, password: password, readPreferences: read, searchHistory: search}
	return s.register(mux)
}

func (s *service) register(mux *http.ServeMux) error {
	if _, err := s.db.Exec(context.Background(), schema+confirmationSchema); err != nil {
		return err
	}
	s.started = time.Now().UTC()
	s.sessions = make(map[string]session)
	mux.HandleFunc("POST /sessions", s.login)
	mux.HandleFunc("GET /memory/{agent}", s.personal(s.memory))
	mux.HandleFunc("POST /history/{agent}/search", s.personal(s.search))
	mux.HandleFunc("GET /status", s.protected(s.status))
	mux.HandleFunc("GET /operations/{id}", s.protected(s.history))
	mux.HandleFunc("GET /events/{id}", s.protected(s.history))
	mux.HandleFunc("DELETE /sessions", s.logout)
	if socket, image := os.Getenv("ZAGENT_SOCKET"), os.Getenv("ZAGENT_IMAGE"); socket != "" && image != "" {
		if _, err := s.db.Exec(context.Background(), sandbox.Schema); err != nil {
			return err
		}
		mux.HandleFunc("/sandboxes/", s.protected(s.sandboxes(socket, image)))
		path := os.Getenv("ZAGENT_TOOL_DIRECTORY")
		if path != "" || os.Getenv("ZAGENT_BACKUP_CONFIG") != "" {
			if _, err := s.db.Exec(context.Background(), toolkit.Schema); err != nil {
				return err
			}
		}
		if path != "" {
			s.tools(mux, socket, image, path)
		}
	}
	if err := s.governance(mux); err != nil {
		return err
	}
	return s.backups(mux)
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil && dec.Decode(new(any)) == io.EOF
}

func (s *service) login(w http.ResponseWriter, r *http.Request) {
	var c struct{ Operator, Password, Ledger string }
	if !decodeJSON(w, r, 4096, &c) || c.Password == "" || c.Operator == "" {
		s.record(w, r, session{}, 400, "")
		return
	}
	user := session{operator: c.Operator, ledger: c.Ledger}
	if c.Ledger != "" {
		if code := user.signIn(r.Context(), c.Password); code != 200 {
			s.record(w, r, session{}, code, "")
			return
		}
	} else if !user.admin() || subtle.ConstantTimeCompare([]byte(c.Password), []byte(s.password)) != 1 {
		s.record(w, r, session{}, 401, "")
		return
	} else {
		user.expires = time.Now().Add(15 * time.Minute)
	}
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		w.WriteHeader(503)
		return
	}
	if !s.record(w, r, user, 200, "") {
		return
	}
	token := hex.EncodeToString(buf[:])
	s.mu.Lock()
	for k, v := range s.sessions {
		if !time.Now().Before(v.expires) {
			delete(s.sessions, k)
		}
	}
	s.sessions[token] = user
	s.connectOrganization(token, user)
	s.mu.Unlock()
	reply(w, map[string]string{"token": token})
}

func (s *service) authenticate(w http.ResponseWriter, r *http.Request, logout bool) (session, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	s.mu.Lock()
	user := s.sessions[token]
	if ok && logout {
		s.disconnectOrganization(token)
		delete(s.sessions, token)
	}
	s.mu.Unlock()
	if !ok || !time.Now().Before(user.expires) {
		s.record(w, r, session{}, 401, "")
		return session{}, false
	}
	if !logout && user.ledger != "" {
		if code := user.verify(r.Context()); code != 200 {
			s.record(w, r, user, code, "")
			return session{}, false
		}
	}
	return user, true
}

func (s *service) logout(w http.ResponseWriter, r *http.Request) {
	if user, ok := s.authenticate(w, r, true); ok {
		s.record(w, r, user, 204, "")
	}
}

func (u session) admin() bool {
	if u.ledger == "" {
		return u.operator == "admin"
	}
	return u.oitAdmin()
}

type endpoint func(http.ResponseWriter, *http.Request, session)

func (s *service) protected(next endpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := s.authenticate(w, r, false)
		if !ok {
			return
		}
		if !user.admin() {
			s.record(w, r, user, 403, "")
			return
		}
		if r.Pattern == "/sandboxes/" {
			r = r.WithContext(context.WithValue(r.Context(), adminKey{}, true))
		}
		next(w, r, user)
	}
}

func (s *service) status(w http.ResponseWriter, r *http.Request, user session) {
	if s.record(w, r, user, 200, "running") {
		reply(w, map[string]any{"status": "running", "startedAt": s.started})
	}
}
