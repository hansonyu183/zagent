package httpapi

import (
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
)

func exerciseChannel(deps Dependencies, router http.Handler) {
	login := httptest.NewRequest("POST", apiRoot+"/_session/signin", strings.NewReader(`{"operator":"worker","password":"abc123"}`))
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set("X-OIT-Client", "service")
	login.Header.Set(browserLedgerHeader, "trial")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, login)
	var session sessionResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &session) != nil {
		log.Fatal("employee sign-in failed")
	}
	runChannel(deps, session.Token, session.CSRFToken)
	os.Exit(0)
}

func runChannel(deps Dependencies, token, csrf string) {
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set(browserLedgerHeader, "trial")
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-CSRF-Token", csrf)
	dispatchChannel(deps, r)
}
