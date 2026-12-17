// Package sandbox exposes the host management routes for a dedicated Docker engine.
package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"regexp"
	"time"
)

const owner = "com.zagent.agent"

var agentID = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,62}$")

type manager struct {
	client http.Client
	image  string
}

func New(socket, image string, isAdmin func(*http.Request) bool) http.Handler {
	m := &manager{image: image, client: http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sandboxes/{agent}", m.status)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAdmin(r) {
			w.WriteHeader(403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (m *manager) engine(ctx context.Context, method, path string, in, out any) int {
	var body bytes.Buffer
	if in != nil {
		if json.NewEncoder(&body).Encode(in) != nil {
			return 500
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker/v1.45/containers/"+path, &body)
	if err != nil {
		return 500
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := m.client.Do(req)
	if err != nil {
		return 502
	}
	defer res.Body.Close()
	if res.StatusCode == 404 || res.StatusCode == 409 {
		return res.StatusCode
	}
	if res.StatusCode >= 400 {
		return 502
	}
	if out != nil && json.NewDecoder(res.Body).Decode(out) != nil {
		return 502
	}
	return 200
}

type container struct {
	ID     string
	Config struct{ Labels map[string]string }
	State  struct {
		Status                string
		ExitCode              int
		OOMKilled             bool
		Error                 string
		StartedAt, FinishedAt string
	}
}

func (m *manager) inspect(ctx context.Context, id string) (container, int) {
	var c container
	if !agentID.MatchString(id) {
		return c, 400
	}
	code := m.engine(ctx, "GET", "zagent-"+id+"/json", nil, &c)
	if code == 200 && c.Config.Labels[owner] != id {
		return container{}, 409
	}
	return c, code
}

func (m *manager) status(w http.ResponseWriter, r *http.Request) {
	c, code := m.inspect(r.Context(), r.PathValue("agent"))
	if code != 200 {
		w.WriteHeader(code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"id": c.ID, "status": c.State.Status})
}
