package management

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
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
		if errors.Is(err, oit.ErrOffline) {
			// Publication and its audit entry share one transaction. A later
			// revocation failure must not generate a second operation.
			w.Header().Set("X-Operation-ID", id)
			audit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if _, e := s.db.Exec(audit, "UPDATE management_operations SET code=503,status='revocation-pending' WHERE id=$1", id); e != nil {
				log.Print("organization revocation pending; audit update failed")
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
	// One complete administrator snapshot. A relationships include indirect
	// superiors; neither those edges nor selfRelation can establish Top.
	var out struct {
		Ledger string
		People []struct {
			Operator, Employment                   string
			State                                  organization.State
			EmployeeID, UnitID, Department, PostID *string
			Superiors                              []string
			SelfRelation                           *bool
		}
	}
	code := u.request(ctx, "GET", directoryPath, nil, &out)
	if code == 403 {
		return snapshot, oit.ErrDenied
	}
	if code != 200 || out.Ledger != ledger {
		return snapshot, oit.ErrUnavailable
	}
	snapshot.Ledger = out.Ledger
	self := false
	for _, row := range out.People {
		if row.EmployeeID == nil || row.UnitID == nil || row.Department == nil || row.PostID == nil || row.Superiors == nil || row.SelfRelation == nil {
			return snapshot, oit.ErrUnavailable
		}
		if row.Operator == u.operator && row.State == organization.Active {
			self = true
		}
		p := organization.Person{Operator: row.Operator, State: row.State, Employee: *row.EmployeeID, Department: *row.Department, Post: *row.PostID}
		switch row.Employment {
		case "departed", "active":
			if p.Employee == "" {
				return snapshot, oit.ErrUnavailable
			}
			p.Employed = row.Employment == "active"
			p.ConfirmedDeparture = row.Employment == "departed"
		case "unknown":
		default:
			return snapshot, oit.ErrUnavailable
		}
		p.EmployeeKnown = row.Employment != "unknown" || p.Department != "" || p.Post != ""
		snapshot.People = append(snapshot.People, p)
	}
	if !self {
		return snapshot, oit.ErrUnavailable
	}
	return snapshot, nil
}
