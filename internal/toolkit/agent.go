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

	"github.com/jackc/pgx/v5"
)

func Code(err error) int {
	switch {
	case err == nil:
		return 200
	case errors.Is(err, invalid), errors.Is(err, pgx.ErrNoRows):
		return 400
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

func (l Library) agent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	d, err := readDirectory(l.DirectoryFile)
	if err != nil {
		w.WriteHeader(503)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	hash := sha256.Sum256([]byte(token))
	encoded := hex.EncodeToString(hash[:])
	id := ""
	for agent, p := range d {
		if hmac.Equal([]byte(p.TokenSHA256), []byte(encoded)) {
			id = agent
			break
		}
	}
	if !ok || token == "" || id == "" {
		w.WriteHeader(401)
		return
	}
	var result any
	if r.Method == "GET" || r.Method == "HEAD" {
		result, err = l.catalog(r.Context())
	} else {
		tool := r.PathValue("tool")
		if !identifier.MatchString(tool) {
			w.WriteHeader(400)
			return
		}
		input, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
		if e != nil {
			w.WriteHeader(400)
			return
		}
		result, err = l.use(r.Context(), id, tool, d[id], r.Pattern == "POST /request/{tool}", input)
	}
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
		result[name] = append(result[name], version)
	}
	return result, rows.Err()
}

type Receipt struct {
	Agent     string `json:"agent"`
	Version   string `json:"version"`
	Digest    string `json:"digest"`
	Signature string `json:"signature"`
}

func (l Library) use(ctx context.Context, id, tool string, p Principal, request bool, input []byte) (any, error) {
	tx, err := l.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.Background())
	var i Install
	err = tx.QueryRow(ctx, "SELECT coalesce(installs->$2::text,'{}') FROM tool_library WHERE name=$1 FOR SHARE", tool, id).Scan(&i)
	if err != nil {
		return nil, err
	}
	action := "call"
	var result any
	switch {
	case request:
		action = "request"
		result = map[string]string{"requested": tool}
	case !i.Enabled || !i.Granted || !p.allows(tool):
		err = denied
	default:
		// Sign outside the runtime with the authenticated principal’s key. The container
		// receives one framed payload and never sees the token or signing key.
		var digest string
		digest, err = l.Runtime.execute(ctx, tool, i, hex.EncodeToString(input))
		if err == nil {
			mac := hmac.New(sha256.New, []byte(p.Keys[tool]))
			mac.Write([]byte(strings.Join([]string{id, tool, i.Version, digest}, "\x00")))
			result = Receipt{id, i.Version, digest, hex.EncodeToString(mac.Sum(nil))}
		}
	}
	if history(ctx, tx, tool, id, action, i.Version, err) != nil || tx.Commit(ctx) != nil {
		return nil, unavailable
	}
	return result, err
}
