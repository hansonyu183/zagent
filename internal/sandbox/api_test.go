package sandbox_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hansonyu183/zagent/internal/sandbox"
)

func TestManagementBoundary(t *testing.T) {
	h := sandbox.New("/missing.sock", "image", func(r *http.Request) bool { return r.Header.Get("Authorization") == "test-admin" })
	for _, tc := range []struct {
		id    string
		admin bool
		want  int
	}{
		{"alice", false, 403}, {"INVALID", true, 400}, {"alice", true, 502},
	} {
		r := httptest.NewRequest("GET", "/sandboxes/"+tc.id, nil)
		if tc.admin {
			r.Header.Set("Authorization", "test-admin")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%+v: got %d", tc, w.Code)
		}
	}
}

func TestLimitsRequireExactKeys(t *testing.T) {
	h := sandbox.New("/missing.sock", "image", func(*http.Request) bool { return true })
	for _, method := range []string{"POST", "PUT"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/sandboxes/alice", strings.NewReader(`{"CPUS":1,"MEMORYMIB":64}`)))
		if w.Code != 400 {
			t.Errorf("%s: got %d", method, w.Code)
		}
	}
}
