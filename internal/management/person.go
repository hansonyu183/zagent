package management

import (
	"errors"
	"net/http"

	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
)

// personScope is request-local identity, never a grant to read content.
type personScope struct {
	actor oit.Identity
	admin bool
	agent string
}

// person keeps both tokens inside management. Pass only the verified scope
// to the in-process consumer. On failure the response has already been written.
func (s *service) person(w http.ResponseWriter, r *http.Request) (personScope, bool) {
	u, ok := s.authenticate(w, r, false)
	if !ok {
		return personScope{}, false
	}
	id := oit.Identity{Ledger: u.ledger, Operator: u.operator}
	if u.admin() {
		return personScope{admin: true, actor: id}, true
	}

	self, err := freehandhost.ResolveSelf(r.Context(), s.db, id)
	if err != nil {
		code := 503
		if errors.Is(err, governance.Forbidden) {
			code = 403
		}
		s.record(w, r, u, code, "")
		return personScope{}, false
	}
	return personScope{agent: self.Agent, actor: id}, true
}
