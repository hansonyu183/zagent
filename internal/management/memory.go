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

func (s *service) memory(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.person(w, r)
	if !ok {
		return
	}
	target := r.PathValue("agent")
	actor := session{ledger: scope.actor.Ledger, operator: scope.actor.Operator}
	audit := func(code int) bool {
		return s.record(w, r, actor, code, fmt.Sprintf("%x", sha256.Sum256([]byte(target))))
	}
	if !sandbox.ValidAgentID(target) || r.URL.RawQuery != "" || r.ContentLength != 0 {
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
	if s.readPreferences == nil {
		audit(503)
		return
	}
	version, prefs, err := s.readPreferences(r.Context(), target, self, scope.admin)
	switch {
	case errors.Is(err, governance.Forbidden):
		audit(403)
	case errors.Is(err, governance.Conflict):
		audit(409)
	case err != nil || version < 0 || prefs == nil || (version == 0 && len(prefs) > 0):
		audit(503)
	case audit(200):
		reply(w, map[string]any{"version": version, "preferences": prefs})
	}
}
