// Compiled only into the management package test in the disposable integration tree.
package management

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestABDeliveryDecision(t *testing.T) {
	db, err := pgxpool.New(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Ask the trusted AB host for fresh evidence on every Current call.
	requests := os.NewFile(3, "execution keys")
	defer requests.Close()
	send, receive := json.NewEncoder(requests), json.NewDecoder(os.Stdin)
	store := Confirmations{DB: db, Current: func(ctx context.Context, key string) (OperationEvidence, error) {
		var evidence OperationEvidence
		if err := send.Encode(key); err != nil {
			return evidence, err
		}
		err := receive.Decode(&evidence)
		return evidence, err
	}}
	decideEmployeeAB(t, store, os.Getenv("ZA43_EXECUTION"))
}
