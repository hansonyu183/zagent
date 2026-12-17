// Test overlay in the isolated oit-go process, before any listener starts.
// The synthetic login sequence is fixed here, never supplied in a signing request.
package httpapi

import (
	"crypto/ed25519"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/hansonyu183/oit-go/tests/collabintent"
)

func employeeSession(router http.Handler, operator string) *http.Request {
	login := httptest.NewRequest("POST", apiRoot+"/_session/signin", strings.NewReader(`{"operator":"`+operator+`","password":"abc123"}`))
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set("X-OIT-Client", "service")
	login.Header.Set(browserLedgerHeader, "trial")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, login)
	var s sessionResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &s) != nil || s.Token == "" || s.CSRFToken == "" {
		log.Fatal("fixture sign-in")
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set(browserLedgerHeader, "trial")
	r.Header.Set("Authorization", "Bearer "+s.Token)
	r.Header.Set("X-CSRF-Token", s.CSRFToken)
	return r
}

func signFixture(h api, router http.Handler) {
	operators := []string{"worker"}
	if os.Getenv("ZA57_MODE") == "signed" {
		operators = []string{"manager", "worker"}
	}
	var r *http.Request
	pub, key, err := ed25519.GenerateKey(nil)
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	if err != nil || out.Encode(pub) != nil {
		log.Fatal("fixture key")
	}
	for i := 0; ; i++ {
		var input struct {
			RequestID, Action string
			Shown             collabintent.Request
		}
		if err := in.Decode(&input); err == io.EOF {
			os.Exit(0)
		} else if err != nil {
			log.Fatal("fixture input")
		}
		if i < len(operators) {
			r = employeeSession(router, operators[i])
		}
		proof, err := h.signCollaboration(r, input.RequestID, input.Shown, input.Action, "abc123", key)
		if err != nil || out.Encode(proof) != nil {
			log.Fatal("fixture signature")
		}
	}
}
