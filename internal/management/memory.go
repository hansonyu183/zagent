package management

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/sandbox"
)

// ReadPreferences is a trusted host client, never the private Inbox pool.
// With admin=false re-resolve self to target and read exactly that partition.
// With admin=true self is empty. Reject ambiguous partitions. Return only the
// current validated closed preferences, including an empty map after forgetting.
type ReadPreferences func(ctx context.Context, target string, self oit.Identity, admin bool) (version int64, preferences map[string]string, err error)

var errReaderUnavailable = errors.New("personal reader unavailable")

// Both operations use the same per-request identity, target gate and audit.
func (s *service) personal(load func(http.ResponseWriter, *http.Request, string, oit.Identity, bool) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, ok := s.person(w, r)
		if !ok {
			return
		}
		target := r.PathValue("agent")
		actor := session{ledger: scope.actor.Ledger, operator: scope.actor.Operator}
		audit := func(code int) bool {
			return s.record(w, r, actor, code, fmt.Sprintf("%x", sha256.Sum256([]byte(target))))
		}
		if !sandbox.ValidAgentID(target) || r.URL.RawQuery != "" {
			audit(400)
			return
		}
		self := scope.actor
		if scope.admin {
			self = oit.Identity{}
		} else if target != scope.agent {
			audit(403)
			return
		}
		data, err := load(w, r, target, self, scope.admin)
		switch {
		case errors.Is(err, governance.Invalid):
			audit(400)
		case errors.Is(err, governance.Forbidden):
			audit(403)
		case errors.Is(err, governance.Conflict):
			audit(409)
		case err != nil:
			audit(503)
		case audit(200):
			reply(w, data)
		}
	}
}

func (s *service) memory(_ http.ResponseWriter, r *http.Request, target string, self oit.Identity, admin bool) (any, error) {
	if r.ContentLength != 0 {
		return nil, governance.Invalid
	}
	if s.readPreferences == nil {
		return nil, errReaderUnavailable
	}
	version, prefs, err := s.readPreferences(r.Context(), target, self, admin)
	if err != nil {
		return nil, err
	}
	if version < 0 || prefs == nil || (version == 0 && len(prefs) > 0) {
		return nil, errReaderUnavailable
	}
	return map[string]any{"version": version, "preferences": prefs}, nil
}
