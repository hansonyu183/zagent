package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/hansonyu183/zagent/internal/endpoint"
)

type result struct {
	ID   string          `json:"id"`
	Code int             `json:"code"`
	Data json.RawMessage `json:"data,omitempty"`
}

func main() {
	path := ""
	args := os.Args[1:]
	switch {
	case len(args) == 1 && args[0] == "status":
		path = "/status"
	case len(args) == 2 && args[0] == "status":
		path = "/sandboxes/" + url.PathEscape(args[1])
	case len(args) == 2 && args[0] == "recovery":
		path = "/recovery/" + url.PathEscape(args[1])
	case len(args) == 2 && args[0] == "govern":
		path = "/governance/" + url.PathEscape(args[1])
	case len(args) == 2 && args[0] == "search" && args[1] != "":
		path = "/history/" + url.PathEscape(args[1]) + "/search"
	case len(args) == 2 && args[0] == "memory" && args[1] != "":
		path = "/memory/" + url.PathEscape(args[1])
	case len(args) == 2 && args[0] == "audit":
		path = "/operations/" + url.PathEscape(args[1])
	default:
		fmt.Fprintln(os.Stderr, "usage: zagentctl status [agent] | memory AGENT | search AGENT | audit ID | govern ACTION | recovery ACTION (password on stdin, then JSON for search/govern/recovery)")
		os.Exit(2)
	}
	res := run(path)
	json.NewEncoder(os.Stdout).Encode(res)
	if res.Code != 200 {
		os.Exit(1)
	}
}

func run(path string) result {
	client := http.Client{Timeout: 40 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if strings.HasPrefix(path, "/recovery/") {
		client.Timeout = 0
	}
	token := ""
	call := func(method, path string, body io.Reader) result {
		req, err := http.NewRequest(method, "http://"+endpoint.Address()+path, body)
		if err != nil {
			return result{}
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := client.Do(req)
		if err != nil {
			return result{}
		}
		defer res.Body.Close()
		out := result{ID: res.Header.Get("X-Operation-ID"), Code: res.StatusCode}
		if out.Code == 200 && json.NewDecoder(res.Body).Decode(&out.Data) != nil {
			return result{}
		}
		return out
	}
	in := bufio.NewScanner(os.Stdin)
	if !in.Scan() {
		return result{}
	}
	creds, _ := json.Marshal(map[string]string{"operator": os.Getenv("ZAGENT_OPERATOR"), "ledger": os.Getenv("OIT_LEDGER"), "password": in.Text()})
	login := call("POST", "/sessions", bytes.NewReader(creds))
	if login.Code != 200 {
		return login
	}
	var session struct{ Token string }
	if json.Unmarshal(login.Data, &session) != nil || session.Token == "" {
		return result{}
	}
	token = session.Token
	defer call("DELETE", "/sessions", nil)
	if strings.HasPrefix(path, "/history/") || strings.HasPrefix(path, "/governance/") || strings.HasPrefix(path, "/recovery/") {
		if !in.Scan() {
			return result{}
		}
		return call("POST", path, bytes.NewReader(in.Bytes()))
	}
	return call("GET", path, nil)
}
