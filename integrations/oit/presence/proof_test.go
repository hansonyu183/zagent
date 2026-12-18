package presence

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestPresenceVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/presence-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		PublicKey, Ledger, Operator, Status, Wake, WrongAudience, ExtraTarget string
		Now                                                                   int64
	}
	if err = json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	key, err := base64.RawURLEncoding.DecodeString(v.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(v.Now, 0)
	for purpose, proof := range map[string]string{Status: v.Status, Wake: v.Wake} {
		c, err := Verify(key, proof, purpose, now)
		if err != nil || c.Ledger != v.Ledger || c.Operator != v.Operator {
			t.Fatal(purpose, c, err)
		}
	}
	deny := func(proof, purpose string, at time.Time) {
		t.Helper()
		if c, err := Verify(key, proof, purpose, at); err == nil || c != (Claims{}) {
			t.Fatal("accepted invalid presence proof")
		}
	}
	deny(v.Wake, Status, now)
	deny(v.Status, Wake, now)
	deny(v.WrongAudience, Wake, now)
	deny(v.ExtraTarget, Wake, now)
	deny(v.Wake, Wake, time.Unix(1800000060, 0))
}
