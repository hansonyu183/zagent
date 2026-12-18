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
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-OIT-Client") != "service" || r.Header.Get("X-OIT-Ledger") != "east" || r.Header.Get("Authorization") != "Bearer synthetic" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/v1/_session":
			w.Write([]byte(`{"ledger":"east","operator":"manager"}`))
		case "/api/v1/_admin/organization":
			w.Write([]byte(`{"ledger":"east","people":[
			{"operator":"manager","state":"active","employeeId":"","unitId":"","department":"","postId":"","employment":"unknown","selfRelation":true,"superiors":[]},
			{"operator":"worker","state":"active","employeeId":"e1","unitId":"","department":"sales","postId":"lead","employment":"departed","selfRelation":false,"superiors":["manager","other"]},
			{"operator":"other","state":"disabled","employeeId":"e2","unitId":"sales","department":"","postId":"","employment":"unknown","selfRelation":false,"superiors":["manager"]}]}`))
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
	if s.People[0].Top || s.People[1] != (organization.Person{Operator: "worker", Employee: "e1", State: organization.Active, EmployeeKnown: true, Department: "sales", Post: "lead", ConfirmedDeparture: true}) ||
		s.People[2] != (organization.Person{Operator: "other", Employee: "e2", State: organization.Disabled}) {
		t.Fatal("employee and account status conflated")
	}
	if _, err := readOrganization(ctx, "west"); err == nil {
		t.Fatal("foreign ledger accepted")
	}
}
