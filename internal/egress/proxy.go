// Package egress binds a CONNECT-only proxy to the sandbox selected by the host.
package egress

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/internal/tunnel"
	"github.com/hashicorp/yamux"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Proxy struct {
	DB            *pgxpool.Pool
	Socket, Agent string
}

func (p Proxy) Serve(ctx context.Context) error {
	id, code := sandbox.OwnedID(ctx, p.Socket, p.Agent)
	if code != 200 {
		return fmt.Errorf("sandbox unavailable (%d)", code)
	}
	cmd := exec.CommandContext(ctx, "docker", "-H", "unix://"+p.Socket, "exec", "-i", id, "/usr/local/bin/zagent-bridge")
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	defer cmd.Wait()
	pipe := tunnel.Pipe{ReadCloser: out, WriteCloser: in}
	defer pipe.Close()
	config := yamux.DefaultConfig()
	config.LogOutput = io.Discard
	session, err := yamux.Server(pipe, config)
	if err != nil {
		return err
	}
	defer session.Close()
	server := http.Server{Handler: p, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	return server.Serve(session)
}

func (p Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	target, ok := p.authorize(ctx, r)
	if !ok {
		w.WriteHeader(403)
		return
	}
	// Dial the exact address checked by governance, never resolve a second time.
	upstream, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
	if err != nil {
		w.WriteHeader(502)
		return
	}
	client, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		upstream.Close()
		return
	}
	rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
	if rw.Flush() != nil {
		client.Close()
		upstream.Close()
		return
	}
	tunnel.Join(client, rw.Reader, upstream)
}

func (p Proxy) authorize(ctx context.Context, r *http.Request) (string, bool) {
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		return "", false
	}
	defer tx.Rollback(context.Background())
	target := p.target(ctx, tx, r)
	code := 403
	if target != "" {
		code = 200
	}
	action := fmt.Sprintf("network/%x", sha256.Sum256([]byte(r.Host)))
	if _, err = tx.Exec(ctx, "INSERT INTO sandbox_events(agent,action,code) VALUES($1,$2,$3)", p.Agent, action, code); err != nil || tx.Commit(ctx) != nil {
		return "", false
	}
	return target, code == 200
}

func (p Proxy) target(ctx context.Context, tx pgx.Tx, r *http.Request) string {
	host, port, err := net.SplitHostPort(strings.ToLower(r.Host))
	number, parse := strconv.ParseUint(port, 10, 16)
	host = strings.TrimSuffix(host, ".")
	if r.Method != http.MethodConnect || err != nil || parse != nil || number == 0 || host == "" || strings.Contains(host, ":") || strings.HasPrefix(host, "zagent-") {
		return ""
	}
	port = strconv.FormatUint(number, 10)
	resource := "network:" + host + ":" + port
	ip, err := netip.ParseAddr(host)
	if err != nil {
		// Do not relay arbitrary DNS queries for offline or allowlisted clients.
		effective, err := governance.Effective(ctx, tx, governance.Target{Agent: p.Agent})
		if err != nil {
			return ""
		}
		rules := effective.(map[string]string)
		mode := rules["network"]
		if mode == "offline" || (mode == "allowlist" && rules[resource] != "allow") {
			return ""
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		if err != nil || len(ips) == 0 {
			return ""
		}
		ip = ips[0].Unmap()
	}
	peer, err := sandbox.Peer(ctx, p.Socket, ip.String())
	if err != nil {
		return ""
	}
	_, err = governance.CheckPolicy(ctx, tx, governance.Check{Agent: p.Agent, Resource: resource, IP: ip.String(), Peer: peer})
	if err != nil {
		return ""
	}
	return net.JoinHostPort(ip.String(), port)
}
