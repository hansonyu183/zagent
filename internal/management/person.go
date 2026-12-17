package management

import (
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
)

// personScope is request-local identity, never a grant to read content.
type personScope struct {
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
	if u.admin() {
		return personScope{admin: true}, true
	}

	// Resolve the active binding and enabled personal Agent in one snapshot.
	var agent string
	err := s.db.QueryRow(r.Context(), `SELECT a.id FROM oit_bindings b
 JOIN oit_agents o USING(agent) JOIN gov_agents a ON a.id=b.agent
 WHERE b.ledger=$1 AND b.operator=$2 AND b.state='active'
 AND o.kind='user' AND a.owner_id IS NULL AND a.enabled`, u.ledger, u.operator).Scan(&agent)
	if err != nil {
		code := 503
		if errors.Is(err, pgx.ErrNoRows) {
			code = 403
		}
		s.record(w, r, u, code, "")
		return personScope{}, false
	}
	return personScope{agent: agent}, true
}
