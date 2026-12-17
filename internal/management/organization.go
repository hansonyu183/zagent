package management

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/hansonyu183/zagent/internal/organization"
	"github.com/jackc/pgx/v5"
)

type organizationSync struct {
	organization *organization.Directory
	syncToken    string
	stopSync     context.CancelFunc
	connections  chan struct{}
}

type organizationSession struct{}

func (u session) oitAdmin() bool {
	return u.ledger != "" && os.Getenv("OIT_ADMIN") == u.ledger+":"+u.operator
}

// Called under service.mu. Only the latest authorized connection owns a timer.
// No password, service identity or long-lived grant is available at cold start.
func (s *service) connectOrganization(token string, u session) {
	if u.ledger == "" {
		return
	}
	if !u.oitAdmin() {
		if s.sessions[s.syncToken].ledger == u.ledger {
			select {
			case s.connections <- struct{}{}:
			default:
			}
		}
		return
	}
	if s.stopSync != nil {
		s.stopSync()
	}
	ctx, stop := context.WithDeadline(context.Background(), u.expires)
	ctx = context.WithValue(ctx, organizationSession{}, u)
	s.connections = make(chan struct{}, 1)
	s.syncToken, s.stopSync = token, stop
	go s.organization.Run(ctx, u.ledger, s.connections, func(error) {
		if ctx.Err() == nil {
			log.Print("organization refresh incomplete; check directory access and pending revocations")
		}
	})
}

func (s *service) disconnectOrganization(token string) {
	if token == s.syncToken && s.stopSync != nil {
		s.stopSync()
		s.syncToken, s.stopSync, s.connections = "", nil, nil
	}
}

func (s *service) syncOrganization(w http.ResponseWriter, r *http.Request, u session) {
	if u.ledger == "" {
		s.record(w, r, u, 403, "")
		return
	}
	var input *struct{}
	if !decodeJSON(w, r, 64<<10, &input) || input == nil {
		s.record(w, r, u, 400, "")
		return
	}
	var result any
	var id string
	ctx := context.WithValue(r.Context(), organizationSession{}, u)
	err := s.organization.Sync(ctx, u.ledger, func(tx pgx.Tx, data any) error {
		result = data
		var err error
		id, err = insertOperation(tx, r, u, 200, "")
		return err
	})
	if err != nil {
		if id != "" {
			// Publication and its audit entry share one transaction. A later
			// revocation failure must not generate a second operation.
			w.Header().Set("X-Operation-ID", id)
			if errors.Is(err, oit.ErrOffline) {
				audit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				if _, e := s.db.Exec(audit, "UPDATE management_operations SET code=503,status='revocation-pending' WHERE id=$1", id); e != nil {
					log.Print("organization revocation pending; audit update failed")
				}
			}
			w.WriteHeader(503)
			return
		}
		code := 503
		if errors.Is(err, oit.ErrDenied) {
			code = 403
		}
		s.record(w, r, u, code, "")
		return
	}
	w.Header().Set("X-Operation-ID", id)
	reply(w, result)
}

func readOrganization(ctx context.Context, ledger string) (organization.Snapshot, error) {
	var snapshot organization.Snapshot
	u, ok := ctx.Value(organizationSession{}).(session)
	if !ok || !u.oitAdmin() || u.ledger != ledger || !time.Now().Before(u.expires) {
		return snapshot, oit.ErrDenied
	}
	if code := u.verify(ctx); code != 200 {
		return snapshot, oit.ErrUnavailable
	}
	// #19 uses the administrator-only, unpaged users directory. The employee
	// list below may be scoped and must never decide membership or account state.
	var out struct {
		Code *int
		Data struct {
			Resource string
			Rows     []struct {
				ID       string `json:"user_id"`
				Employee string `json:"emp_id"`
				State    string
			}
			Next string
		}
	}
	code := u.request(ctx, "GET", directoryPath, nil, &out)
	if code == 403 {
		return snapshot, oit.ErrDenied
	}
	if code != 200 || out.Code == nil || *out.Code != 0 || out.Data.Resource != "users" || out.Data.Next != "" {
		return snapshot, oit.ErrUnavailable
	}
	snapshot.Ledger = ledger
	self, profiles := false, false
	for _, row := range out.Data.Rows {
		p := organization.Person{Operator: row.ID, Employee: row.Employee}
		switch strings.ToUpper(row.State) {
		case "A":
			p.State = organization.Active
			if row.ID == u.operator {
				self = true
			}
		case "B", "D":
			p.State = organization.Disabled
		default:
			return snapshot, oit.ErrUnavailable
		}
		profiles = profiles || row.Employee != ""
		snapshot.People = append(snapshot.People, p)
	}
	if !self {
		return snapshot, oit.ErrUnavailable
	}
	if profiles {
		records := u.employees(ctx)
		if records == nil {
			log.Print("employee profiles unavailable; department, post and departure unknown")
		}
		for i := range snapshot.People {
			p := &snapshot.People[i]
			if e, ok := records[p.Employee]; ok {
				p.EmployeeKnown = true
				p.Department, p.Post = e.DepartmentID, e.PostID
				p.ConfirmedDeparture = e.State == "Y"
			}
		}
	}
	return snapshot, nil
}

type employee struct {
	ID, DepartmentID, PostID, State string
}

// Publish enrichment only after the last authorized page. Missing rows are unknown.
func (u session) employees(ctx context.Context) map[string]employee {
	records := make(map[string]employee)
	const path = "/pdu/app_dept_emp/employees?limit=100"
	next := path
	for {
		var page struct {
			Items []employee
			Next  string
		}
		if u.request(ctx, "GET", next, nil, &page) != 200 || page.Items == nil {
			return nil
		}
		for _, e := range page.Items {
			if _, duplicate := records[e.ID]; e.ID == "" || duplicate {
				return nil
			}
			records[e.ID] = e
		}
		if page.Next == "" {
			return records
		}
		if len(page.Items) == 0 || page.Items[len(page.Items)-1].ID != page.Next {
			return nil
		}
		next = path + "&after=" + url.QueryEscape(page.Next)
	}
}
