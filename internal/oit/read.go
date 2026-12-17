package oit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"
)

// Request is assembled by the trusted channel adapter. Current is empty
// outside OIT. Sessions holds only live proofs from authenticated connections.
type Request struct {
	Agent    string
	Current  string
	Ledgers  []string
	Sessions map[string]string `json:"-"`
}

type Receipt struct {
	Source               Identity
	Number, NativeAmount string
}

// The tool service contacts only its configured origin. Never proxy or follow
// a redirect with the operator's proof.
var direct = &http.Transport{}

func (s *Service) get(ctx context.Context, ledger, token, path string, out any) error {
	if token == "" {
		return ErrDenied
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoint+"/api/v1/"+path, nil)
	if err != nil {
		return ErrUnavailable
	}
	return send(req, ledger, token, out)
}

func send(req *http.Request, ledger, token string, out any) error {
	req.Header.Set("X-OIT-Client", "service")
	return exchangeJSON(req, ledger, token, out)
}

func exchangeJSON(req *http.Request, ledger, token string, out any) error {
	ctx, cancel := context.WithTimeout(req.Context(), 5*time.Second)
	defer cancel()
	req.Header.Set("X-OIT-Ledger", ledger)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := direct.RoundTrip(req.WithContext(ctx))
	if err != nil {
		return ErrUnavailable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		return ErrDenied
	case 200:
		if model := req.Header.Get("X-OIT-Model-Version"); model != "" && res.Header.Get("X-OIT-Model-Version") != model {
			return ErrUnavailable
		}
		if json.NewDecoder(res.Body).Decode(out) == nil {
			return nil
		}
	}
	return ErrUnavailable
}

func (s *Service) verify(ctx context.Context, id Identity, token string) error {
	var actual Identity
	if err := s.get(ctx, id.Ledger, token, "_session", &actual); err != nil {
		return err
	}
	if actual != id || actual.Operator == "" || actual.Ledger == "" {
		return ErrDenied
	}
	return nil
}

func (s *Service) primary(ctx context.Context, agent string) (string, error) {
	var ledger string
	err := s.db.QueryRow(ctx, "SELECT ledger FROM oit_bindings WHERE agent=$1 AND is_primary", agent).Scan(&ledger)
	return ledger, err
}

// Recheck after upstream I/O so Stop during exchange or a multi-ledger
// read cannot release the result under a now inactive binding.
func (s *Service) active(ctx context.Context, agent string, ledgers []string) error {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM oit_bindings WHERE agent=$1 AND ledger=ANY($2) AND state='active'`, agent, ledgers).Scan(&n)
	if err != nil {
		return err
	}
	if n != len(ledgers) {
		return ErrDenied
	}
	return nil
}

func (s *Service) access(ctx context.Context, r Request, ledger string, readAB bool) (Identity, string, error) {
	id := Identity{Ledger: ledger}
	token, online := r.Sessions[ledger]
	var sealed []byte
	err := s.db.QueryRow(ctx, `SELECT operator,CASE WHEN $3 THEN sealed END FROM oit_bindings
 WHERE agent=$1 AND ledger=$2 AND state='active'`, r.Agent, ledger, !online && s.grants != nil).Scan(&id.Operator, &sealed)
	if err != nil {
		return Identity{}, "", err
	}

	if !online {
		b := Binding{r.Agent, id}
		grant, err := s.open(b, sealed)
		if err != nil {
			return Identity{}, "", err
		}
		// Always exchange afresh, including after expiry or restart. Do not replay operations.
		a, err := s.grants.Exchange(ctx, b, grant)
		if err != nil {
			return Identity{}, "", ErrOffline
		}
		if readAB && !a.CanReadAB {
			return Identity{}, "", ErrDenied
		}
		if err := s.active(ctx, r.Agent, []string{ledger}); err != nil {
			return Identity{}, "", err
		}
		token = a.Token
	}
	if err := s.verify(ctx, id, token); err != nil {
		return Identity{}, "", err
	}
	return id, token, nil
}

// Organization resolves only the primary. It does not grant access to personnel data.
func (s *Service) Organization(ctx context.Context, r Request) (Identity, error) {
	ledger, err := s.primary(ctx, r.Agent)
	if err != nil {
		return Identity{}, err
	}
	id, _, err := s.access(ctx, r, ledger, false)
	if err != nil {
		return Identity{}, err
	}
	if err = s.active(ctx, r.Agent, []string{id.Ledger}); err != nil {
		return Identity{}, err
	}
	return id, nil
}

// Receipts reads one predefined operation per ledger and never returns partial results.
func (s *Service) Receipts(ctx context.Context, r Request, number string) ([]Receipt, error) {
	if number == "" || number == "." || number == ".." {
		return nil, ErrDenied
	}
	ledgers := r.Ledgers
	if len(ledgers) == 0 {
		current := r.Current
		if current == "" {
			var err error
			current, err = s.primary(ctx, r.Agent)
			if err != nil {
				return nil, err
			}
		}
		ledgers = []string{current}
	}
	var result []Receipt
	for _, target := range ledgers {
		id, token, err := s.access(ctx, r, target, true)
		if err != nil {
			return nil, err
		}
		var row Receipt
		if err = s.get(ctx, id.Ledger, token, "sup/v_ab/by-number/"+url.PathEscape(number), &row); err != nil {
			return nil, err
		}
		if row.Number != number || row.NativeAmount == "" {
			return nil, ErrUnavailable
		}

		row.Source = id
		result = append(result, row)
	}
	if err := s.active(ctx, r.Agent, ledgers); err != nil {
		return nil, err
	}
	return result, nil
}

// CheckReceiptAccess rebuilds the offline catalog from a fresh exchange.
// The subsequent call must independently authenticate and enforce scope.
func (s *Service) CheckReceiptAccess(ctx context.Context, agent, ledger string) error {
	_, _, err := s.access(ctx, Request{Agent: agent}, ledger, true)
	if err != nil {
		return err
	}
	return s.active(ctx, agent, []string{ledger})
}

// CheckBoundLogin verifies the live session without activating a binding
// or granting tool access.
func (s *Service) CheckBoundLogin(ctx context.Context, b Binding, token string) error {
	id, _, err := s.access(ctx, Request{Agent: b.Agent, Sessions: map[string]string{b.Ledger: token}}, b.Ledger, false)
	if err != nil {
		return err
	}
	if id != b.Identity {
		return ErrDenied
	}
	return nil
}
