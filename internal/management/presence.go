package management

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"time"

	hostapi "github.com/hansonyu183/zagent/internal/endpoint"
	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/principal"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Presence accepts only the channel operation and its employee proof.
// The host rechecks the personal binding in the transaction for each call.
// The result describes local state only, never channel reachability.
func Presence(ctx context.Context, platform *pgxpool.Pool, action, proof string) (sandbox.FreehandState, error) {
	key := os.Getenv("ZAGENT_PRESENCE_PUBLIC_KEY")
	if key == os.Getenv("ZAGENT_CONFIRM_PUBLIC_KEY") {
		return sandbox.FreehandState{}, governance.Forbidden
	}
	id, err := verifyPresence(key, action, proof, time.Now().Unix())
	if err != nil {
		return sandbox.FreehandState{}, err
	}
	op, err := logOperation(ctx, platform, session{channel: id.Channel, subject: id.Subject}, "presence/"+action, 0, "")
	if err != nil {
		return sandbox.FreehandState{}, err
	}
	var state sandbox.FreehandState
	if action == "wake" {
		state, err = freehandhost.Wake(ctx, platform, id)
	} else {
		state, err = freehandhost.Status(ctx, platform, id)
	}
	code := 200
	if errors.Is(err, governance.Forbidden) {
		code = 403
	} else if err != nil {
		code = 503
	}
	if _, e := platform.Exec(ctx, "UPDATE management_operations SET code=$2 WHERE id=$1", op, code); e != nil {
		return sandbox.FreehandState{}, e
	}
	return state, err
}

// ServePresence runs only inside the manager on a dedicated private listener.
func ServePresence(ctx context.Context, l net.Listener, db *pgxpool.Pool) error {
	key := os.Getenv("ZAGENT_PRESENCE_PUBLIC_KEY")
	if _, err := proofKey(key); err != nil || key == os.Getenv("ZAGENT_CONFIRM_PUBLIC_KEY") {
		return governance.Forbidden
	}
	return serveFrames(ctx, l, func(ctx context.Context, conn net.Conn) {
		action, proof, ok := hostapi.ReadPresence(conn)
		if !ok {
			return
		}
		state, err := Presence(ctx, db, action, proof)
		if result := presenceResult(state, err); result != "" {
			io.WriteString(conn, result)
		}
	})
}

func serveFrames(ctx context.Context, l net.Listener, handle func(context.Context, net.Conn)) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer conn.Close()
			ctx, cancel := context.WithTimeout(ctx, hostapi.PresenceTimeout)
			defer cancel()
			end, _ := ctx.Deadline()
			if conn.SetDeadline(end) == nil {
				handle(ctx, conn)
			}
		}()
	}
}

func presenceResult(state sandbox.FreehandState, err error) string {
	switch {
	case errors.Is(err, governance.Forbidden):
		return hostapi.Denied
	case err != nil:
		return ""
	case !state.Running:
		return hostapi.Sleeping
	case state.AdapterReady:
		return hostapi.Probe
	default:
		return hostapi.Pending
	}
}

func verifyPresence(key, action, proof string, now int64) (principal.Identity, error) {
	raw, err := signedPayload(key, proof)
	if err != nil || (action != "status" && action != "wake") || !json.Valid(raw) {
		return principal.Identity{}, governance.Forbidden
	}
	var id principal.Identity
	var audience, purpose string
	var issued, expires int64
	// Consume each exact key once. Struct decoding accepts aliases and duplicates.
	fields := map[string]any{"aud": &audience, "purpose": &purpose, "channel": &id.Channel, "subject": &id.Subject, "iat": &issued, "exp": &expires}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if start, _ := dec.Token(); start != json.Delim('{') {
		return principal.Identity{}, governance.Forbidden
	}
	for dec.More() {
		token, _ := dec.Token()
		name := token.(string)
		if fields[name] == nil || dec.Decode(fields[name]) != nil {
			return principal.Identity{}, governance.Forbidden
		}
		delete(fields, name)
	}
	if audience != "zagent.management.channel-presence.v1" || purpose != action || id.Channel == "" || id.Subject == "" || !validProofTime(issued, expires, now) {
		return principal.Identity{}, governance.Forbidden
	}
	return id, nil
}
