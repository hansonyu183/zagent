package management

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/organization"
)

func TestOrganizationSource(t *testing.T) {
	// Only the employee service supplies the departure fact. An incomplete
	// projection must never be interpreted as a roster or a departure.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-OIT-Ledger") != "east" || r.Header.Get("Authorization") != "Bearer synthetic" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/v1/_session":
			w.Write([]byte(`{"ledger":"east","operator":"manager"}`))
		case "/api/v1/mup/mup_user/users":
			w.Write([]byte(`{"code":0,"data":{"resource":"users","rows":[{"user_id":"manager","state":"A"},{"user_id":"worker","state":"A","emp_id":"e1"},{"user_id":"other","state":"B","emp_id":"e2","unit_id":"sales"}]}}`))
		case "/api/v1/pdu/app_dept_emp/employees":
			if r.URL.Query().Get("after") == "" {
				w.Write([]byte(`{"items":[{"id":"e1","state":"Y","stopped":true,"departmentId":"sales","postId":"lead"}],"next":"e1"}`))
			} else if r.URL.Query().Get("after") == "e1" {
				w.Write([]byte(`{"items":[{"id":"unrelated","state":"N"}]}`))
			} else {
				w.WriteHeader(400)
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	t.Setenv("OIT_URL", server.URL)
	t.Setenv("OIT_ADMIN", "east:manager")
	u := session{operator: "manager", ledger: "east", proof: "synthetic", expires: time.Now().Add(time.Minute)}
	ctx := context.WithValue(context.Background(), organizationSession{}, u)
	s, err := readOrganization(ctx, "east")
	if err != nil || len(s.People) != 3 {
		t.Fatal("invalid user directory", err)
	}
	if s.People[1] != (organization.Person{Operator: "worker", Employee: "e1", State: organization.Active, EmployeeKnown: true, Department: "sales", Post: "lead", ConfirmedDeparture: true}) ||
		s.People[2] != (organization.Person{Operator: "other", Employee: "e2", State: organization.Disabled}) {
		t.Fatal("employee and account status conflated")
	}
	if _, err := readOrganization(ctx, "west"); err == nil {
		t.Fatal("foreign ledger accepted")
	}
}
