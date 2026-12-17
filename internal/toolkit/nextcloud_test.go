package toolkit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
)

func TestNextcloudCreate(t *testing.T) {
	const target = "writer:team:finance:balance.csv"
	file := cloudFile{target, []byte("party,balance\r\nsynthetic,123.45\r\n")}
	program, _, err := release(Nextcloud, "1")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", program)
	cmd.Stdin = strings.NewReader(hex.EncodeToString(file.Content) + "\n")
	result, err := cmd.Output()
	digest := fmt.Sprintf("%x", sha256.Sum256(file.Content))
	if err != nil || string(result) != "1 "+digest+"\n" {
		t.Fatal("wrong package receipt", err)
	}
	for _, code := range []int{201, 403, 412, 307} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var stored string
			var methods []string
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/ocs/v2.php/cloud/user" {
					io.WriteString(w, `{"ocs":{"meta":{"status":"ok"},"data":{"id":"writer","groups":[]}}}`)
					return
				}
				methods = append(methods, r.Method)
				user, pass, ok := r.BasicAuth()
				if !ok || user != "writer" || pass != "synthetic" || r.URL.Path != "/remote.php/dav/files/writer/team/finance/balance.csv" {
					t.Error("wrong writer or target")
				}
				if r.Method == "PUT" {
					if r.Header.Get("If-None-Match") != "*" {
						t.Error("missing precondition")
					}
					if code == 201 {
						data, _ := io.ReadAll(r.Body)
						stored = string(data)
					}
					w.WriteHeader(code)
					return
				}
				io.WriteString(w, stored)
			}))
			defer server.Close()
			writer := CloudWriter{Host: server.Listener.Addr().String(), Account: "writer", AppPassword: "synthetic", Targets: []string{target, "writer:team:..:balance.csv"}}
			for _, other := range []string{"writer:team:..:balance.csv", "writer:team:finance:copy.csv", "admin:team:finance:balance.csv"} {
				if writer.destination(other) != "" {
					t.Fatal("unexpected target")
				}
			}
			err := writer.create(context.Background(), server.Client().Transport, writer.destination(file.Target), file.Content, digest)
			server.Close()
			if code == 201 {
				if err != nil || stored != string(file.Content) || strings.Join(methods, ",") != "PUT,GET" {
					t.Fatal("missing readback", err)
				}
			} else if err == nil || len(methods) != 1 || stored != "" {
				t.Fatal("unexpected fallback")
			}
		})
	}
}

func TestNextcloudWriter(t *testing.T) {
	w := CloudWriter{Agent: "a", Account: "writer", Purpose: "personal-write", AppPassword: "synthetic", Targets: []string{"writer:t:f:x"}}
	if !w.configured("a") || w.configured("b") {
		t.Fatal("wrong owner")
	}
	w.Purpose = "materials-read"
	if w.configured("a") {
		t.Fatal("read-only identity")
	}
	w.Purpose = "personal-write"
	w.Account = "admin"
	if w.configured("a") {
		t.Fatal("administrator")
	}
	w.Account = "writer"
	server := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ocs/v2.php/cloud/user" {
			t.Error("attempted write")
		}
		io.WriteString(rw, `{"ocs":{"meta":{"status":"ok"},"data":{"id":"writer","groups":["admin"]}}}`)
	}))
	defer server.Close()
	w.Host = server.Listener.Addr().String()
	if w.create(context.Background(), server.Client().Transport, w.destination(w.Targets[0]), []byte("private"), "") != denied {
		t.Fatal("administrator group")
	}
}
