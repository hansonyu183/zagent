package httpapi

import (
	"errors"
	"fmt"
	"log"

	"github.com/hansonyu183/oit-go/internal/firstsend"
	"github.com/hansonyu183/oit-go/internal/usecase"
)

func (run *channelRun) scenario() {
	checks := run.host.TrackReference()
	input := firstsend.Request{ClientRequestID: "one", Entry: "business", Text: "核对收货 cold-marker", Context: firstsend.Context{Document: &firstsend.Document{Ledger: "trial", Type: "AB", Number: "AB-1"}}}
	first := run.send(input, "probe status wake probe deliver read")
	input.Entry = "chat"
	if first.State != "completed" || first.Reply != "recorded" || run.send(input, "probe read") != first {
		log.Fatal("unexpected AB receipt")
	}
	// Retain the exact successful retry proof in this process only.
	proof := run.lastRead
	fmt.Println("retry verified")
	var signal string
	if _, err := fmt.Scanln(&signal); err != nil || signal != "restricted" {
		log.Fatal("missing scope change")
	}
	if got, err := run.channel.Dispatch(run.request, run.deps, input); !errors.Is(err, usecase.ErrNotFound) || got != (ChannelReceipt{}) {
		log.Fatal("channel failed to deny", err)
	}
	ctx := run.request.Context()
	target, err := run.host.Probe(ctx, "trial", "worker")
	if err != nil || target == nil {
		log.Fatal("receiver unavailable")
	}
	if reply, err := target.Read(ctx, first.MessageID, first.ConversationID, proof); err == nil || reply != "" || checks.Allowed != 3 || checks.Denied != 1 || run.host.Calls != 1 {
		log.Fatal("receiver failed to deny on original reference")
	}
	log.Print("source restriction denied Dispatch and signed Receiver.Read, one execution")
}
