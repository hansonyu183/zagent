package employee

import (
	"crypto/ed25519"
	"database/sql"
	"net/http"

	"github.com/hansonyu183/zagent/integrations/oit/authority"
	"github.com/hansonyu183/zagent/integrations/oit/firstsend"
)

type Authority interface {
	firstsend.Sources
	OnlineActor(*http.Request) (authority.Actor, error)
}

func Prepare(h Authority, r *http.Request, db *sql.DB, input firstsend.Request) (firstsend.Prepared, error) {
	if db == nil {
		return firstsend.Prepared{}, authority.ErrUnavailable
	}
	actor, err := h.OnlineActor(r)
	if err != nil {
		return firstsend.Prepared{}, err
	}
	return firstsend.Prepare(r.Context(), db, actor, input, h)
}

func Sign(h Authority, r *http.Request, db *sql.DB, key ed25519.PrivateKey, purpose string, m firstsend.Message) (string, error) {
	if db == nil {
		return "", authority.ErrUnavailable
	}
	actor, err := h.OnlineActor(r)
	if err != nil {
		return "", err
	}
	return firstsend.Sign(r.Context(), db, key, actor, purpose, m, h)
}
