package toolkit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/hansonyu183/zagent/internal/egress"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5"
)

// APIConnection belongs to one trusted directory entry. Neither the URL nor
// authentication material is taken from tool input. Only approved GETs run.
type APIConnection struct {
	Agent, Host, Token, Spec, SHA256 string
	Headers                          map[string]string
	Operations                       map[string]string // operationId -> exact OpenAPI path template
}
type apiQuery struct {
	Connection, Operation string
	Params                map[string]string
}

func (a APIConnection) request(ctx context.Context, q apiQuery) (*http.Request, error) {
	host, port, err := net.SplitHostPort(a.Host)
	path := a.Operations[q.Operation]
	if err != nil || host == "" || port == "" || strings.ContainsAny(a.Host, "/@?#%\\") || a.Token == "" || !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#%\\") {
		return nil, denied
	}
	raw, err := os.ReadFile(a.Spec)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != a.SHA256 {
		return nil, dependency
	}
	var spec struct {
		OpenAPI string
		Paths   map[string]struct {
			Get struct {
				OperationID string
				Parameters  []struct {
					Name, In string
					Required bool
				}
			}
		}
	}
	if json.Unmarshal(raw, &spec) != nil || !strings.HasPrefix(spec.OpenAPI, "3.") {
		return nil, dependency
	}
	op := spec.Paths[path].Get
	if op.OperationID != q.Operation || op.OperationID == "" {
		return nil, denied
	}
	query := url.Values{}
	for _, p := range op.Parameters {
		if p.In == "header" {
			continue
		}
		v, ok := q.Params[p.Name]
		if !ok && !p.Required {
			continue
		}
		if v == "" {
			return nil, invalid
		}
		switch p.In {
		case "path":
			if v == "." || v == ".." || strings.ContainsAny(v, "/\\%?#\x00") {
				return nil, invalid
			}
			path = strings.ReplaceAll(path, "{"+p.Name+"}", url.PathEscape(v))
		case "query":
			query.Set(p.Name, v)
		default:
			return nil, invalid
		}
		delete(q.Params, p.Name)
	}
	if len(q.Params) != 0 || strings.ContainsAny(path, "{}") {
		return nil, invalid
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+a.Host+path, nil)
	if err != nil {
		return nil, invalid
	}
	req.URL.RawQuery = query.Encode()
	for k, v := range a.Headers {
		if !strings.HasPrefix(http.CanonicalHeaderKey(k), "X-") {
			return nil, denied
		}
		req.Header.Set(k, v)
	}
	req.Header.Set("Authorization", "Bearer "+a.Token)
	return req, nil
}

func (l Library) transport(id, host string) http.RoundTripper {
	proxy := egress.Proxy{DB: l.DB, Socket: l.Runtime.Socket, Agent: id}
	return &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if !strings.EqualFold(addr, host) {
			return nil, denied
		}
		target, ok := proxy.AuthorizeTarget(ctx, &http.Request{Host: host, Method: http.MethodConnect})
		if !ok {
			return nil, denied
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", target)
	}}
}

func (l Library) query(ctx context.Context, tx pgx.Tx, id string, p Principal, i Install, expected string, input []byte) (json.RawMessage, string, error) {
	var q apiQuery
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF || !identifier.MatchString(q.Connection) {
		return nil, "", invalid
	}
	a := p.Connections[q.Connection]
	operation := q.Connection + "." + q.Operation
	if i.Mode != "private" || a.Agent != id || !p.policy.AllowsOperation("openapi", operation) {
		return nil, "", denied
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := a.request(ctx, q)
	if err != nil {
		return nil, "", err
	}
	digest, err := l.Runtime.execute(ctx, "openapi", i, hex.EncodeToString(input), expected)
	if err != nil || digest != fmt.Sprintf("%x", sha256.Sum256(input)) {
		return nil, "", dependency
	}
	data, err := readJSON(l.transport(id, a.Host), req)
	if err != nil {
		return nil, "", err
	}
	// A policy may have been revoked while waiting on the external service.
	policies, err := governance.Policies(ctx, tx, []string{id})
	if err != nil {
		return nil, "", unavailable
	}
	if !policies[id].AllowsCall("openapi") || !policies[id].AllowsOperation("openapi", operation) {
		return nil, "", denied
	}
	data, err = json.Marshal(data)
	if err != nil {
		return nil, "", dependency
	}
	return data, fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func readJSON(tr http.RoundTripper, req *http.Request) (json.RawMessage, error) {
	res, err := tr.RoundTrip(req)
	if err != nil {
		return nil, unavailable
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, denied
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(data) > limit || !json.Valid(data) {
		return nil, dependency
	}
	return data, nil
}
