package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/integrations/oit/firstsend"
)

func TestDeskReceipt(t *testing.T) {
	r := record{account{"east", "worker"}, firstsend.Request{ClientRequestID: "original", Entry: "chat", Text: "核对收货"}}
	for _, failure := range []string{"", "denied"} {
		var request, screen bytes.Buffer
		stream := struct {
			io.Reader
			io.Writer
		}{strings.NewReader(`{"MessageID":"m","ConversationID":"c","State":"completed","Reply":"hello\u001b[2J","error":"` + failure + `"}`), &request}
		err := exchange(stream, &screen, r, session{Token: "token", CSRFToken: "csrf"})
		var sent struct {
			Ledger, Token, CSRFToken string
			Input                    firstsend.Request
		}
		if json.Unmarshal(request.Bytes(), &sent) != nil || sent.Ledger != "east" || sent.Token != "token" || sent.CSRFToken != "csrf" || sent.Input != r.Input {
			t.Fatal("request mismatch")
		}
		if (err == nil) != (failure == "") || strings.Contains(screen.String(), "hello") != (failure == "") || strings.ContainsAny(screen.String(), "\x1b") {
			t.Fatal("unsafe receipt display")
		}
	}
}
