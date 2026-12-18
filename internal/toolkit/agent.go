package toolkit

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

func Code(err error) int {
	switch {
	case err == nil:
		return 200
	case errors.Is(err, invalid), errors.Is(err, pgx.ErrNoRows):
		return 400
	case errors.Is(err, unauthenticated):
		return 401
	case errors.Is(err, denied):
		return 403
	case errors.Is(err, conflict):
		return 409
	case errors.Is(err, dependency):
		return 422
	default:
		return 503
	}
}

func (l Library) AgentHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /catalog", l.agent)
	mux.HandleFunc("POST /request/{tool}", l.agent)
	mux.HandleFunc("POST /call/{tool}", l.agent)
	return mux
}

const maxInput = 8192

type client struct{ sandbox, tokenHash, container string }

// A sandbox stream is bound by host-side Docker ownership. HTTP clients
// authenticate with a unique bearer. Read credentials after any lock wait.
func (l Library) identify(c client) (string, Principal, error) {
	d, err := readDirectory(l.DirectoryFile)
	if err != nil {
		return "", Principal{}, err
	}
	if c.sandbox != "" {
		if p, ok := d[c.sandbox]; ok {
			return c.sandbox, p, nil
		}
	} else {
		for id, p := range d {
			if hmac.Equal([]byte(p.TokenSHA256), []byte(c.tokenHash)) {
				return id, p, nil
			}
		}
	}
	return "", Principal{}, unauthenticated
}

func (l Library) agent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		w.WriteHeader(401)
		return
	}
	hash := sha256.Sum256([]byte(token))
	c := client{tokenHash: hex.EncodeToString(hash[:])}
	input, e := io.ReadAll(io.LimitReader(r.Body, maxInput+1))
	if e != nil {
		w.WriteHeader(400)
		return
	}
	action, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	result, err := l.use(r.Context(), c, action, r.PathValue("tool"), input)
	if err != nil {
		w.WriteHeader(Code(err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func (l Library) catalog(ctx context.Context) (map[string][]string, error) {
	rows, err := l.DB.Query(ctx, "SELECT name,jsonb_object_keys(releases) AS version FROM tool_library ORDER BY name,version")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string][]string{}
	for rows.Next() {
		var name, version string
		if err := rows.Scan(&name, &version); err != nil {
			return nil, err
		}
		if packaged(name, version) {
			result[name] = append(result[name], version)
		}
	}
	return result, rows.Err()
}

type Receipt struct {
	Agent     string `json:"agent"`
	Version   string `json:"version"`
	Digest    string `json:"digest"`
	Signature string `json:"signature"`
}

func (l Library) use(ctx context.Context, c client, action, tool string, input []byte) (any, error) {
	if len(input) > maxInput {
		return nil, invalid
	}
	if action == "catalog" {
		if _, _, err := l.identify(c); err != nil {
			return nil, err
		}
		return l.catalog(ctx)
	}
	if (action != "call" && action != "request") || !identifier.MatchString(tool) {
		return nil, invalid
	}
	tx, err := l.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.Background())
	var state State
	err = tx.QueryRow(ctx, "SELECT releases,installs FROM tool_library WHERE name=$1 FOR SHARE", tool).Scan(&state.Releases, &state.Installs)
	id, p, authErr := l.identify(c)
	if authErr != nil {
		return nil, authErr
	}
	if err != nil {
		return nil, err
	}
	if action == "call" {
		policies, e := governance.Policies(ctx, tx, []string{id})
		if e != nil {
			return nil, unavailable
		}
		p.policy = policies[id]
	}
	i := state.Installs[id]
	var result any
	var digest string
	var data json.RawMessage
	switch {
	case action == "request" && !state.requestable(tool):
		err = denied
	case action == "request":
		result = map[string]string{"requested": tool}
	case !i.Enabled || !i.Granted || !p.allows(tool):
		err = denied
	case !packaged(tool, i.Version):
		err = denied
	case tool == Nextcloud || tool == "openapi":
		if c.sandbox != "" {
			if owner, code := sandbox.OwnedID(ctx, l.Runtime.Socket, id); code != 200 || c.container == "" || owner != c.container {
				err = denied
				break
			}
		}
		if tool == Nextcloud {
			digest, err = l.cloud(ctx, id, p, i, state.Releases[i.Version], input)
		} else {
			data, digest, err = l.query(ctx, tx, id, p, i, state.Releases[i.Version], input)
		}
	default:
		// Sign outside the runtime with the authenticated principal’s key. The container
		// receives one framed payload and never sees the token or signing key.
		digest, err = l.Runtime.execute(ctx, tool, i, hex.EncodeToString(input), state.Releases[i.Version])
	}
	if err == nil && action == "call" {
		mac := hmac.New(sha256.New, []byte(p.Keys[tool]))
		mac.Write([]byte(strings.Join([]string{id, tool, i.Version, digest}, "\x00")))
		receipt := Receipt{id, i.Version, digest, hex.EncodeToString(mac.Sum(nil))}
		result = receipt
		if data != nil {
			result = struct {
				Receipt
				Data json.RawMessage `json:"data"`
			}{receipt, data}
		}
	}
	if history(ctx, tx, tool, id, action, i.Version, err) != nil || tx.Commit(ctx) != nil {
		return nil, unavailable
	}
	return result, err
}
