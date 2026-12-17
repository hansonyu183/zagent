package management

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"time"
)

const directoryPath = "/mup/mup_user/users"

var oitClient = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (u session) request(ctx context.Context, method, path string, body io.Reader, result any) int {
	req, err := http.NewRequestWithContext(ctx, method, os.Getenv("OIT_URL")+"/api/v1"+path, body)
	if err != nil {
		return 503
	}
	req.Header.Set("X-OIT-Ledger", u.ledger)
	directory := path == directoryPath
	if directory {
		req.Header.Set("X-OIT-Model-Version", "oit-application-model-27")
	} else {
		req.Header.Set("X-OIT-Client", "service")
	}
	if u.proof != "" {
		req.Header.Set("Authorization", "Bearer "+u.proof)
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := oitClient.Do(req)
	if err != nil {
		return 503
	}
	defer res.Body.Close()
	if directory && res.StatusCode == 403 {
		return 403
	}
	if res.StatusCode == 401 || res.StatusCode == 403 || res.StatusCode == 400 {
		return 401
	}
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(result) != nil {
		return 503
	}
	return 200
}

func (u *session) signIn(ctx context.Context, password string) int {
	body, _ := json.Marshal(map[string]string{"operator": u.operator, "password": password})
	var auth struct {
		Token     string
		ExpiresAt time.Time
	}
	if code := u.request(ctx, "POST", "/_session/signin", bytes.NewReader(body), &auth); code != 200 {
		return code
	}
	if auth.Token == "" || !auth.ExpiresAt.After(time.Now()) {
		return 401
	}
	u.proof, u.expires = auth.Token, auth.ExpiresAt
	u.operator = ""
	return u.verify(ctx)
}

// Use only the canonical identity from oit-go. Its administrator flag is not a grant.
func (u *session) verify(ctx context.Context) int {
	var current struct{ Ledger, Operator string }
	if code := u.request(ctx, "GET", "/_session", nil, &current); code != 200 {
		return code
	}
	if current.Ledger != u.ledger || current.Operator == "" || (u.operator != "" && u.operator != current.Operator) {
		return 401
	}
	u.operator = current.Operator
	return 200
}
