// Compiled only through a read-only overlay in the pinned oit-go module.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"

	"github.com/hansonyu183/oit-go/internal/firstsend"
	"github.com/hansonyu183/oit-go/internal/identity"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func main() {
	db, err := sql.Open("pgx", "")
	if err != nil {
		panic(err)
	}
	defer db.Close()
	actor := identity.Actor{Ledger: "trial", Operator: "worker"}
	prepare := func(key, entry, text, conversation string) firstsend.Message {
		m, err := firstsend.Prepare(context.Background(), db, actor, firstsend.Request{
			ClientRequestID: key, Entry: entry, Text: text, ConversationID: conversation,
		})
		if err != nil {
			panic(err)
		}
		return m
	}
	const first = "首轮 first-local-marker"
	const next = "续聊 continue-local-marker"
	m := prepare("one", "chat", first, "")
	messages := []firstsend.Message{
		m, prepare("one", "business", first, ""),
		prepare("two", "business", next, m.ConversationID), prepare("two", "chat", next, ""),
	}
	if err := json.NewEncoder(os.Stdout).Encode(messages); err != nil {
		panic(err)
	}
}
