package channel_test

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/hansonyu183/zagent/integrations/oit"
	"github.com/hansonyu183/zagent/integrations/oit/authority"
	"github.com/hansonyu183/zagent/integrations/oit/firstsend"
)

func TestPrepareSigned(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db := database(t, "dbname=channel")
	ledger, name := "trial", "ledger"
	var ref firstsend.Context
	if dbName := os.Getenv("ZA40_WEST"); dbName != "" {
		ledger = "west"
		name = dbName
		ref.Selection = &firstsend.Selection{
			{Document: firstsend.Document{Ledger: ledger, Type: "AB", Number: "AB-2"}, ID: "4"},
			{Document: firstsend.Document{Ledger: ledger, Type: "AB", Number: "AB-1"}, ID: "1"},
		}
	} else if os.Getenv("ZA40_PAYABLE") == "1" {

		ref.Filters = &firstsend.PayableFilters{Ledger: ledger, Report: "ds_012", Supplier: "S1", DueThrough: "2026-01-31"}
	}
	h, _ := server(t, ledger, name, ref.Filters != nil)
	r := online(t, h, ledger, "worker")
	pub, key, err := ed25519.GenerateKey(nil)
	check(err)
	check(os.WriteFile(os.Getenv("ZA40_KEY"), pub, 0600))
	type signed struct {
		Message       firstsend.Message
		Deliver, Read string
	}
	prepare := func(id, entry, text, conversation string) signed {
		prepared, err := employee.Prepare(h, r, db, firstsend.Request{ClientRequestID: id, Entry: entry, Text: text, ConversationID: conversation, Context: ref})
		check(err)
		m := prepared.Message
		deliver, err := employee.Sign(h, r, db, key, firstsend.Deliver, m)
		check(err)
		read, err := employee.Sign(h, r, db, key, firstsend.Read, firstsend.Message{MessageID: m.MessageID, ConversationID: m.ConversationID})
		check(err)
		return signed{m, deliver, read}
	}
	const first = "首轮 cold-marker"
	const next = "续聊 hot-marker"
	m := prepare("one", "chat", first, "")
	retry := prepare("one", "business", first, "")
	ref = firstsend.Context{}
	messages := []signed{m, retry, prepare("two", "business", next, m.Message.ConversationID)}
	if os.Getenv("ZA40_UPDATE") == "1" {
		messages = append(messages, prepare("three", "chat", "fresh-marker", ""))
	} else {
		messages = append(messages, prepare("two", "chat", next, ""))
	}
	if os.Getenv("ZA49_HOLD") == "1" {
		ref.Selection = m.Message.Context.Selection
		messages = append(messages, prepare("held", "business", "held-marker", ""))
	}
	data, err := json.Marshal(messages)
	check(err)
	check(os.WriteFile(os.Getenv("ZA40_PREPARED"), data, 0600))
}

func TestPayableAccess(t *testing.T) {
	h, _ := server(t, "trial", "ledger", true)
	a := authority.Actor{Ledger: os.Getenv("ZA40_LEDGER"), Operator: os.Getenv("ZA40_OPERATOR")}
	r := online(t, h, a.Ledger, a.Operator)
	err := h.CheckPayable(r.Context(), a)
	switch {
	case err == nil:
		fmt.Println("allowed")
	case errors.Is(err, authority.ErrForbidden):
		fmt.Println("forbidden")
	default:
		t.Fatal(err)
	}
}
