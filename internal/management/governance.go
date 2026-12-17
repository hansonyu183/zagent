package management

import (
	"context"
	"errors"
	"net/http"
	"os"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (s *service) governance(mux *http.ServeMux) error {
	ctx := context.Background()
	if _, err := s.db.Exec(ctx, governance.Schema); err != nil {
		return err
	}
	identities, err := oit.New(ctx, s.db, os.Getenv("OIT_URL"), nil, nil)
	if err != nil {
		return err
	}
	directory := governance.Directory{Identities: identities}
	routes := map[string]endpoint{
		"create":     command(s, directory.Create),
		"agents":     command(s, governance.List),
		"associate":  command(s, directory.Associate),
		"department": command(s, governance.SetDepartment),
		"activate":   command(s, directory.Activate),
		"sync": func(w http.ResponseWriter, r *http.Request, u session) {
			operators, code := u.operators(r.Context())
			if code != 200 {
				s.record(w, r, u, code, "")
				return
			}
			command(s, func(ctx context.Context, tx pgx.Tx, _ struct{}) (any, error) {
				return directory.Sync(ctx, tx, u.ledger, operators)
			})(w, r, u)
		},
		"template":      command(s, governance.SaveTemplate),
		"assign":        command(s, governance.Assign),
		"effective":     command(s, governance.Effective),
		"check":         command(s, governance.CheckPolicy),
		"key":           command(s, governance.SaveKey),
		"revoke":        command(s, governance.Revoke),
		"instruction":   command(s, governance.ReadInstruction),
		"instructions":  command(s, governance.SaveInstruction),
		"framework":     command(s, governance.SaveFramework),
		"configuration": command(s, governance.ReadConfiguration),
		"model":         command(s, governance.Configure),
		"models":        command(s, governance.Inventory),
		"limits":        command(s, governance.SetLimits),
		"alerts":        command(s, governance.Alerts),
		"usage":         command(s, governance.Report),
	}
	for name, handler := range routes {
		mux.HandleFunc("POST /governance/"+name, s.protected(handler))
	}
	return nil
}

func (u session) operators(ctx context.Context) ([]governance.Operator, int) {
	if u.ledger == "" {
		return nil, 403
	}
	var out struct {
		Data struct {
			Resource string
			Rows     []governance.Operator
		}
	}
	if code := u.request(ctx, "GET", directoryPath, nil, &out); code != 200 {
		return nil, code
	}
	if out.Data.Resource != "users" {
		return nil, 503
	}
	return out.Data.Rows, 200
}

func command[T any](s *service, run func(context.Context, pgx.Tx, T) (any, error)) endpoint {
	return func(w http.ResponseWriter, r *http.Request, u session) {
		var input *T
		if !decodeJSON(w, r, 64<<10, &input) || input == nil {
			s.record(w, r, u, 400, "")
			return
		}
		ctx := r.Context()
		tx, err := s.db.Begin(ctx)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		defer tx.Rollback(ctx)
		data, err := run(ctx, tx, *input)
		if err != nil {
			tx.Rollback(ctx)
			var pg *pgconn.PgError
			code := 503
			switch {
			case errors.Is(err, governance.Invalid):
				code = 400
			case errors.Is(err, governance.Forbidden):
				code = 403
			case errors.Is(err, pgx.ErrNoRows):
				code = 404
			case errors.Is(err, governance.Conflict), errors.Is(err, oit.ErrDenied), errors.As(err, &pg) && (pg.Code == "23505" || pg.Code == "23503"):
				code = 409
			}
			s.record(w, r, u, code, "")
			return
		}
		var status string
		if summary, ok := data.(interface{ AuditStatus() string }); ok {
			status = summary.AuditStatus()
		}
		id, err := insertOperation(tx, r, u, 200, status)
		if err != nil || tx.Commit(ctx) != nil {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("X-Operation-ID", id)
		reply(w, data)
	}
}
