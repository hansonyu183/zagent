package management

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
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
	if action == "wake" {
		return freehandhost.Wake(ctx, platform, id)
	}
	return freehandhost.Status(ctx, platform, id)
}

func verifyPresence(key, action, proof string, now int64) (oit.Identity, error) {
	raw, err := signedPayload(key, proof)
	if err != nil || (action != "status" && action != "wake") || !json.Valid(raw) {
		return oit.Identity{}, governance.Forbidden
	}
	var id oit.Identity
	var audience, purpose string
	var issued, expires int64
	// Consume each exact key once. Struct decoding accepts aliases and duplicates.
	fields := map[string]any{"aud": &audience, "purpose": &purpose, "ledger": &id.Ledger, "operator": &id.Operator, "iat": &issued, "exp": &expires}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if start, _ := dec.Token(); start != json.Delim('{') {
		return oit.Identity{}, governance.Forbidden
	}
	for dec.More() {
		token, _ := dec.Token()
		name := token.(string)
		if fields[name] == nil || dec.Decode(fields[name]) != nil {
			return oit.Identity{}, governance.Forbidden
		}
		delete(fields, name)
	}
	if audience != "zagent.management.oit-presence.v1" || purpose != action || id.Ledger == "" || id.Operator == "" || !validProofTime(issued, expires, now) {
		return oit.Identity{}, governance.Forbidden
	}
	return id, nil
}
