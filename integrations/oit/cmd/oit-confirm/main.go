// oit-confirm runs on the employee's trusted workstation, outside the sandbox.
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hansonyu183/zagent/integrations/oit/authority"
	"golang.org/x/term"
)

var unavailable = errors.New("employee confirmation unavailable")

func main() {
	seed := flag.String("seed", "", "private confirmation seed file")
	binary := flag.String("confirm", "", "absolute zagent-confirm path")
	socket := flag.String("decision", "", "private decision socket")
	requests := flag.Int("requests-fd", -1, "trusted parent Unix stream")
	current := flag.Int("current-fd", -1, "exclusive oit-tools -confirm-current Unix stream")
	addr := flag.String("oit", "", "loopback OIT host:port")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	client, err := authority.New(*addr)
	if err != nil || flag.NArg() != 0 {
		os.Exit(2)
	}
	run := func(ctx context.Context, d authority.Client) error {
		if *requests == *current || !filepath.IsAbs(*binary) || !filepath.IsAbs(*socket) || !term.IsTerminal(int(os.Stdin.Fd())) {
			return unavailable
		}
		key, err := loadKey(*seed)
		if err != nil {
			return err
		}
		parent, err := stream(*requests)
		if err != nil {
			return err
		}
		defer parent.Close()
		tool, err := stream(*current)
		if err != nil {
			return err
		}
		defer tool.Close()
		stop := context.AfterFunc(ctx, func() { parent.Close(); tool.Close() })
		defer stop()
		host := adapter{binary: *binary, socket: *socket, key: key, tool: tool}
		return host.serve(ctx, d, parent)
	}
	if run(ctx, client) != nil {
		os.Exit(1)
	}
}

func stream(fd int) (*net.UnixConn, error) {
	if fd < 3 {
		return nil, unavailable
	}
	f := os.NewFile(uintptr(fd), "private")
	if f == nil {
		return nil, unavailable
	}
	defer f.Close()
	c, e := net.FileConn(f)
	if e != nil {
		return nil, unavailable
	}
	u, ok := c.(*net.UnixConn)
	if !ok || u.RemoteAddr() == nil || u.LocalAddr().Network() != "unix" {
		c.Close()
		return nil, unavailable
	}
	return u, nil
}

func loadKey(path string) (ed25519.PrivateKey, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, unavailable
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != ed25519.SeedSize {
		return nil, unavailable
	}
	var seed [ed25519.SeedSize]byte
	if _, err = io.ReadFull(f, seed[:]); err != nil {
		return nil, unavailable
	}
	return ed25519.NewKeyFromSeed(seed[:]), nil
}

type adapter struct {
	binary, socket string
	key            ed25519.PrivateKey
	tool           *net.UnixConn
}

type original struct {
	Key      string
	Original AAOriginal
}
type receipt struct{ State, Result string }

// Resume cannot register a new wait. Use the same immutable original on each check.
func (a adapter) resume(q original) (receipt, error) {
	var got receipt
	if a.tool.SetDeadline(time.Now().Add(15*time.Second)) != nil ||
		json.NewEncoder(a.tool).Encode(struct {
			Mode string
			original
		}{"resume", q}) != nil ||
		json.NewDecoder(a.tool).Decode(&got) != nil {
		// Never associate a late response with another request.
		a.tool.Close()
		return receipt{}, unavailable
	}
	return got, nil
}

func (a adapter) serve(ctx context.Context, d authority.Client, parent *net.UnixConn) error {
	in, out := json.NewDecoder(parent), json.NewEncoder(parent)
	in.DisallowUnknownFields()
	for {
		var q original
		if err := in.Decode(&q); err != nil {
			if err == io.EOF || ctx.Err() != nil {
				return nil
			}
			return unavailable
		}
		if !strings.HasPrefix(q.Key, "aa:") {
			return unavailable
		}
		waiting := func() (string, error) {
			got, err := a.resume(q)
			if err != nil || got.State != "waiting" {
				return "", unavailable
			}
			return got.Result, nil
		}
		var status string
		submit := func(id, proof string) {
			status = "unconfirmed"
			cmd := exec.CommandContext(ctx, a.binary)
			cmd.Env = []string{"ZAGENT_DECISION_SOCKET=" + a.socket}
			cmd.Stdin = strings.NewReader(id + " " + proof)
			if data, err := cmd.Output(); err == nil && string(data) == "recorded\n" {
				status = "recorded"
				return
			}
			got, err := a.resume(q)
			if err == nil && got.Result == id {
				switch got.State {
				case "waiting", "approved", "rejected", "consumed":
					status = got.State
				}
			}
		}
		if err := ReviewAA(d, ctx, q.Original, a.key, waiting, choose, submit); err != nil {
			status = "not_submitted"
		}
		if ctx.Err() != nil {
			return nil
		}
		fmt.Fprintf(os.Stdin, "\n确认回执 %s。此回执不表示办理成功。\n", status)
		if out.Encode(map[string]string{"state": status}) != nil {
			return unavailable
		}
	}
}

// The private pipes have no input for either the choice or the password.
func choose(ctx context.Context, view string) (string, string, error) {
	tty := os.Stdin
	fd := int(tty.Fd())
	state, err := term.GetState(fd)
	if err != nil {
		return "", "", err
	}
	// Interrupt cancels the entire host. Restore echo even on a blocked tty read.
	read := func() ([]byte, error) {
		done := make(chan struct{})
		var input []byte
		var e error
		go func() { input, e = term.ReadPassword(fd); close(done) }()
		select {
		case <-done:
			return input, e
		case <-ctx.Done():
			term.Restore(fd, state)
			return nil, ctx.Err()
		}
	}
	if _, err := fmt.Fprint(tty, view, "仅允许原操作继续一次。输入 同意 或 拒绝，其他输入取消（不回显）\n"); err != nil {
		return "", "", err
	}
	answer, err := read()
	if err != nil {
		return "", "", err
	}
	var choice string
	switch string(answer) {
	case "同意":
		choice = "approved"
	case "拒绝":
		choice = "rejected"
	default:
		return "", "", unavailable
	}
	if _, err := fmt.Fprintf(tty, "\n已选择%s。输入本人 OIT 口令确认（不回显）\n", answer); err != nil {
		return "", "", err
	}
	password, err := read()
	return choice, string(password), err
}
