// Test overlay only. Run in the isolated OIT process after native session
// initialization, before any network listener. The fixture supplies both
// explicit choices; the caller can supply only the original confirmation ID.
package httpapi

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/hansonyu183/oit-go/internal/identity"
	"github.com/hansonyu183/oit-go/internal/usecase"
)

func runEmployeeFixture(h api, router http.Handler) {
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		log.Fatal("employee fixture key")
	}
	out := json.NewEncoder(os.Stdout)
	if out.Encode(base64.RawURLEncoding.EncodeToString(public)) != nil {
		os.Exit(1)
	}
	var id string
	if json.NewDecoder(os.Stdin).Decode(&id) != nil {
		os.Exit(1)
	}

	login := httptest.NewRequest("POST", apiRoot+"/_session/signin", strings.NewReader(`{"operator":"worker","password":"abc123"}`))
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set("X-OIT-Client", "service")
	login.Header.Set(browserLedgerHeader, "west")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, login)
	var session sessionResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &session) != nil || session.Token == "" || session.CSRFToken == "" {
		log.Fatal("employee sign-in failed")
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set(browserLedgerHeader, "west")
	r.Header.Set("Authorization", "Bearer "+session.Token)
	action := employeeAction{ID: id, Choice: "approved", Password: "abc123"}
	if proof, err := h.signConfirmation(r, action, key); err != usecase.ErrForbidden || proof != "" {
		log.Fatal("missing CSRF not rejected as forbidden")
	}
	r.Header.Set("X-CSRF-Token", session.CSRFToken)
	wrong := action
	wrong.Password = "wrong"
	if proof, err := h.signConfirmation(r, wrong, key); err != identity.ErrUnauthenticated || proof != "" {
		log.Fatal("wrong password not rejected as unauthenticated")
	}
	for _, choice := range []string{"approved", "rejected"} {
		action.Choice = choice
		proof, err := h.signConfirmation(r, action, key)
		if err != nil || out.Encode(proof) != nil {
			log.Fatal("employee signing failed")
		}
	}
	os.Exit(0)
}
