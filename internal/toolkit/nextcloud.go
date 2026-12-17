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
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/hansonyu183/zagent/internal/egress"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/jackc/pgx/v5"
)

const Nextcloud = "nextcloud"

// CloudWriter is provisioned only in the trusted per-Agent directory. No
// discovery, sign-in, or credential fallback from other tools or users.
type CloudWriter struct {
	Host, Account, AppPassword string
	Targets                    []string
}

type cloudFile struct {
	Target  string `json:"target"`
	Content []byte `json:"content"`
}

func (w *CloudWriter) destination(target string) string {
	if w.AppPassword == "" || !slices.Contains(w.Targets, target) {
		return ""
	}
	parts := strings.Split(target, ":")
	if len(parts) != 4 || parts[0] != w.Account {
		return ""
	}
	for i, v := range parts {
		if v == "" || v == "." || v == ".." || strings.TrimSpace(v) != v || strings.ContainsAny(v, "/\\%") || strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return ""
		}
		parts[i] = url.PathEscape(v)
	}
	host, _, err := net.SplitHostPort(w.Host)
	if err != nil || host == "" || strings.ContainsAny(w.Host, "/@?#%\\") {
		return ""
	}
	return "https://" + w.Host + "/remote.php/dav/files/" + strings.Join(parts, "/")
}

// NextcloudAvailable exposes only whether this Agent has a usable target.
func (l Library) NextcloudAvailable(ctx context.Context, agent, container, target string) bool {
	_, err := l.use(ctx, client{sandbox: agent, container: container}, "inspect", Nextcloud, []byte(target))
	return err == nil
}

func (l Library) CreateDocument(ctx context.Context, agent, container, target string, content []byte) (Receipt, error) {
	raw, err := json.Marshal(cloudFile{target, content})
	if err != nil {
		return Receipt{}, invalid
	}
	result, err := l.use(ctx, client{sandbox: agent, container: container}, "call", Nextcloud, raw)
	if err != nil {
		return Receipt{}, err
	}
	return result.(Receipt), nil
}

func (l Library) cloud(ctx context.Context, tx pgx.Tx, id string, p Principal, i Install, expected string, input []byte, probe bool) (string, error) {
	w := p.NextcloudWriter
	if i.Mode != "private" {
		return "", denied
	}
	allowed := func(target string) bool {
		if w.destination(target) == "" || !p.policy.AllowsDocumentCreate(target) {
			return false
		}
		decision, err := governance.CheckPolicy(ctx, tx, governance.Check{Agent: id, Resource: "document:" + target + ":read"})
		return err == nil && decision.(map[string]string)["decision"] == "allow"
	}
	if probe {
		if allowed(string(input)) {
			return "", nil
		}
		return "", denied
	}
	var f cloudFile
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if dec.Decode(&f) != nil || dec.Decode(new(any)) != io.EOF || len(f.Content) == 0 {
		return "", invalid
	}
	if !allowed(f.Target) {
		return "", denied
	}
	// Compute the pinned package's expected content hash without giving it
	// any network access, host configuration or credentials.
	digest, err := l.Runtime.execute(ctx, Nextcloud, i, hex.EncodeToString(f.Content), expected)
	if err != nil {
		return "", err
	}
	if digest != fmt.Sprintf("%x", sha256.Sum256(f.Content)) {
		return "", dependency
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	proxy := egress.Proxy{DB: l.DB, Socket: l.Runtime.Socket, Agent: id}
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		target, ok := proxy.AuthorizeTarget(ctx, &http.Request{Host: w.Host, Method: http.MethodConnect})
		if !ok {
			return nil, denied
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", target)
	}}
	return digest, w.create(ctx, tr, f, digest)
}

// Conditional create only. A missing receipt or failed readback is never retried.
func (w *CloudWriter) create(ctx context.Context, tr http.RoundTripper, f cloudFile, digest string) error {
	path := w.destination(f.Target)
	if path == "" {
		return denied
	}
	for _, method := range []string{"PUT", "GET"} {
		var body io.Reader
		if method == "PUT" {
			body = bytes.NewReader(f.Content)
		}
		req, err := http.NewRequestWithContext(ctx, method, path, body)
		if err != nil {
			return invalid
		}
		req.SetBasicAuth(w.Account, w.AppPassword)
		if method == "PUT" {
			req.Header.Set("If-None-Match", "*")
			req.Header.Set("Content-Type", "application/octet-stream")
		}
		res, err := tr.RoundTrip(req)
		if err != nil {
			return unavailable
		}
		if method == "PUT" {
			res.Body.Close()
			switch res.StatusCode {
			case 201:
				continue
			case 401, 403:
				return denied
			case 412:
				return conflict
			default:
				return unavailable
			}
		}
		hash := sha256.New()
		n, err := io.Copy(hash, io.LimitReader(res.Body, int64(len(f.Content)+1)))
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || n != int64(len(f.Content)) || fmt.Sprintf("%x", hash.Sum(nil)) != digest {
			return unavailable
		}
	}
	return nil
}
