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
)

const Nextcloud = "nextcloud"

// CloudWriter is provisioned only in the trusted per-Agent directory. No
// discovery, sign-in, or credential fallback from other tools or users.
type CloudWriter struct {
	Host, Account, AppPassword, Agent, Purpose string
	Targets                                    []string
}

type cloudFile struct {
	Target  string `json:"target"`
	Content []byte `json:"content"`
}

func (w *CloudWriter) configured(agent string) bool {
	return w != nil && w.Agent == agent && w.Purpose == "personal-write" && w.AppPassword != "" && !strings.EqualFold(w.Account, "admin") && len(w.Targets) > 0
}

func (w *CloudWriter) destination(target string) string {
	if !slices.Contains(w.Targets, target) {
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

func (l Library) cloud(ctx context.Context, id string, p Principal, i Install, expected string, input []byte, probe bool) (string, error) {
	w := p.NextcloudWriter
	if i.Mode != "private" || !w.configured(id) {
		return "", denied
	}
	var f cloudFile
	if probe {
		f.Target = string(input)
	} else {
		dec := json.NewDecoder(bytes.NewReader(input))
		dec.DisallowUnknownFields()
		if dec.Decode(&f) != nil || dec.Decode(new(any)) != io.EOF || len(f.Content) == 0 {
			return "", invalid
		}
	}
	path := w.destination(f.Target)
	if path == "" || !p.policy.AllowsDocument(f.Target, "create") || !p.policy.AllowsDocument(f.Target, "read") {
		return "", denied
	}
	if probe {
		return "", nil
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
	return digest, w.create(ctx, tr, path, f.Content, digest)
}

// Verify the application password's actual owner and administrator group
// before any business payload leaves the host. Missing OCS metadata fails closed.
func (w *CloudWriter) personal(ctx context.Context, tr http.RoundTripper) bool {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://"+w.Host+"/ocs/v2.php/cloud/user?format=json", nil)
	if err != nil {
		return false
	}
	req.SetBasicAuth(w.Account, w.AppPassword)
	req.Header.Set("OCS-APIRequest", "true")
	res, err := tr.RoundTrip(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var identity struct {
		OCS struct {
			Meta struct{ Status string }
			Data struct {
				ID     string
				Groups []string
			}
		}
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&identity) != nil {
		return false
	}
	who := identity.OCS.Data
	return identity.OCS.Meta.Status == "ok" && who.ID == w.Account && who.Groups != nil && !slices.Contains(who.Groups, "admin")
}

// Conditional create only. A missing receipt or failed readback is never retried.
func (w *CloudWriter) create(ctx context.Context, tr http.RoundTripper, path string, content []byte, digest string) error {
	if !w.personal(ctx, tr) {
		return denied
	}
	for _, method := range []string{"PUT", "GET"} {
		var body io.Reader
		if method == "PUT" {
			body = bytes.NewReader(content)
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
		n, err := io.Copy(hash, io.LimitReader(res.Body, int64(len(content)+1)))
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || n != int64(len(content)) || fmt.Sprintf("%x", hash.Sum(nil)) != digest {
			return unavailable
		}
	}
	return nil
}
