// The channel has no platform pool, Docker socket or management adapter.
package httpapi

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"

	"github.com/hansonyu183/oit-go/internal/firstsend"
	"github.com/hansonyu183/oit-go/internal/identity"
	"github.com/hansonyu183/oit-go/internal/infra/postgres"
)

type direct struct {
	in   *json.Decoder
	out  *json.Encoder
	deps Dependencies
}

func (d direct) exchange(ctx context.Context, m firstsend.Message, proof string) (ChannelReceipt, error) {
	var got ChannelReceipt
	if err := d.out.Encode(struct {
		Message firstsend.Message
		Proof   string
	}{m, proof}); err != nil {
		return got, err
	}
	// Respond to the receiver's current-employee checks over the inherited pipes.
	for {
		var check *identity.Actor
		if err := d.in.Decode(&check); err != nil {
			return got, err
		}
		if check == nil {
			err := d.in.Decode(&got)
			return got, err
		}
		if err := d.deps.Authenticator.RequireActive(ctx, *check); err != nil {
			return got, err
		}
		if err := d.out.Encode(true); err != nil {
			return got, err
		}
	}
}

func (d direct) Deliver(ctx context.Context, m firstsend.Message, proof string) (ChannelReceipt, error) {
	return d.exchange(ctx, m, proof)
}

func (d direct) Read(ctx context.Context, id, cid, proof string) (ChannelReceipt, error) {
	return d.exchange(ctx, firstsend.Message{MessageID: id, ConversationID: cid}, proof)
}

func dispatchChannel(deps Dependencies, r *http.Request) {
	d := direct{json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout), deps}
	var key ed25519.PrivateKey
	if d.in.Decode(&key) != nil {
		log.Fatal("missing fixture key")
	}
	db, err := postgres.Open("oit_channel", "dbname=channel")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	c := Channel{DB: db, MessageKey: key, Probe: func(_ context.Context, a identity.Actor) (AgentEntry, error) {
		if err := d.out.Encode(a); err != nil {
			return nil, err
		}
		var ready bool
		if d.in.Decode(&ready) != nil || !ready {
			return nil, ErrEntryPending
		}
		return d, nil
	}}
	entry := os.Getenv("ZA46_ENTRY")
	got, err := c.Dispatch(r, deps, firstsend.Request{ClientRequestID: "hot", Entry: entry, Text: "原请求 cold-marker"})
	if entry == "chat" {
		if err != io.EOF || got.State != "" || got.Reply != "" {
			log.Fatal("expected lost delivery response ", err)
		}
	} else if err != nil || got.State != "completed" || got.Reply != "recorded" {
		log.Fatal("unexpected retry ", err)
	}
	if d.out.Encode(got) != nil {
		log.Fatal("receipt observation failed")
	}
}
