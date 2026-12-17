// oit-purchase serializes trusted AA originals. Neither stream is a sandbox
// tool. The OIT terminal alone collects the decision and employee password.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hansonyu183/zagent/internal/oit"
)

type original struct {
	Agent, Ledger, Operator string
	Login                   json.RawMessage
	Check                   oit.AACheck
}
type receipt struct {
	State  string `json:"state"`
	Result string `json:"result,omitempty"`
}

var unavailable = errors.New("private purchase connection unavailable")

func main() {
	if run() != nil {
		os.Exit(1)
	}
}

func run() error {
	verify := flag.Bool("verify", false, "check a saved purchase result only, without an employee terminal")
	flag.Parse()
	if flag.NArg() != 0 {
		return unavailable
	}
	stream := func(fd uintptr) (*net.UnixConn, error) {
		f := os.NewFile(fd, "private")
		if f == nil {
			return nil, unavailable
		}
		defer f.Close()
		c, err := net.FileConn(f)
		if err != nil {
			return nil, err
		}
		u, ok := c.(*net.UnixConn)
		if !ok || u.RemoteAddr() == nil {
			c.Close()
			return nil, unavailable
		}
		return u, nil
	}
	current, err := stream(4)
	if err != nil {
		return err
	}
	defer current.Close()
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	in.DisallowUnknownFields()
	if *verify {
		return out.Encode(verifySaved(current, in))
	}
	terminal, err := stream(3)
	if err != nil {
		return err
	}
	defer terminal.Close()
	for {
		var o original
		if err = in.Decode(&o); err == io.EOF {
			return nil
		} else if err != nil || o.Check.Phase != "permission" {
			return unavailable
		}
		result, err := purchase(current, terminal, o, func(r receipt) error {
			if out.Encode(r) != nil {
				return unavailable
			}
			var saved string
			if in.Decode(&saved) != nil || saved != r.Result {
				return unavailable
			}
			return nil
		})
		if err != nil {
			return err
		}
		if out.Encode(result) != nil {
			return unavailable
		}
	}
}

type originalRequest struct {
	Mode, Key string
	Original  original
}

// Recovery owns a new tool stream, never the terminal. No registration,
// consumption or submission can follow a missing or inconclusive receipt.
func verifySaved(current *net.UnixConn, in *json.Decoder) receipt {
	pending := receipt{State: "unresolved"}
	var o original
	path := os.Getenv("ZAGENT_PURCHASE_EXECUTION")
	if !filepath.IsAbs(path) || in.Decode(&o) != nil || o.Check.Phase != "permission" {
		return pending
	}
	key, err := os.ReadFile(path)
	if err != nil || !strings.HasPrefix(string(key), "aa:") {
		return pending
	}
	r, err := exchange(current, originalRequest{"verify", string(key), o}, 45*time.Second)
	if err != nil || r.State != "snapshot-matched" {
		return pending
	}
	return receipt{State: r.State}
}

// Read one complete frame. No read-ahead or outstanding request is permitted
// when the employee terminal temporarily owns the other copy of this socket.
func exchange(c *net.UnixConn, q any, timeout time.Duration) (receipt, error) {
	var r receipt
	if c.SetDeadline(time.Now().Add(timeout)) != nil || json.NewEncoder(c).Encode(q) != nil {
		return r, unavailable
	}
	line, err := bufio.NewReader(io.LimitReader(c, 4096)).ReadBytes('\n')
	if err != nil || json.Unmarshal(line, &r) != nil {
		return receipt{}, unavailable
	}
	return r, nil
}

func purchase(current, terminal *net.UnixConn, o original, save func(receipt) error) (receipt, error) {
	const timeout = 45 * time.Second
	pending := receipt{State: "unresolved"}
	started, err := exchange(current, struct {
		Mode     string
		Original original
	}{"begin", o}, timeout)
	if err != nil || started.State != "execution" || !strings.HasPrefix(started.Result, "aa:") || save(started) != nil {
		return pending, unavailable
	}
	key := started.Result
	wait, err := exchange(current, key, timeout)
	if err != nil || wait.State != "waiting" || wait.Result == "" {
		return pending, err
	}
	review := struct {
		Key      string
		Original original
	}{key, o}
	decision, err := exchange(terminal, review, 5*time.Minute)
	if err != nil {
		return pending, err
	}
	switch decision.State {
	case "recorded", "approved", "rejected":
	case "waiting", "consumed":
		return pending, nil
	default:
		// not_submitted may mean the terminal lost the shared current stream.
		return pending, unavailable
	}
	// A recorded rejection has the same transport acknowledgement as approval.
	got, err := exchange(current, originalRequest{"resume", key, o}, timeout)
	if err != nil || got.Result != wait.Result {
		return pending, err
	}
	if got.State == "rejected" {
		return receipt{State: "rejected"}, nil
	}
	if got.State != "approved" {
		return pending, nil
	}
	return exchange(current, struct{ Mode, Key string }{"apply", key}, timeout)
}
