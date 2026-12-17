package sandbox

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const Schema = `CREATE TABLE IF NOT EXISTS sandbox_schedule(
 agent text PRIMARY KEY,idle_seconds integer NOT NULL DEFAULT 1800,
 resident boolean NOT NULL DEFAULT false,active boolean NOT NULL DEFAULT false,
 touched timestamptz NOT NULL DEFAULT now());
 CREATE TABLE IF NOT EXISTS sandbox_installations(
 agent text PRIMARY KEY, container_id text NOT NULL, version bigint NOT NULL, digest text NOT NULL);
 CREATE TABLE IF NOT EXISTS sandbox_holds(agent text PRIMARY KEY,phase text NOT NULL);
 CREATE TABLE IF NOT EXISTS sandbox_events(
 at timestamptz NOT NULL DEFAULT now(),agent text NOT NULL,action text NOT NULL,code integer NOT NULL);`

func Managed(db *pgxpool.Pool, socket, image string, isAdmin func(*http.Request) bool) http.Handler {
	m := newManager(socket, image)
	m.db = db
	return m.routes(isAdmin)
}

type policy struct {
	Idle     int  `json:"idleSeconds"`
	Resident bool `json:"resident"`
}

func (m *manager) scheduled(w http.ResponseWriter, r *http.Request, id, action string) {
	var p policy
	if action == "policy" && r.Method == "PUT" {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF || p.Idle < 1 || p.Idle > 2147483647 {
			w.WriteHeader(400)
			return
		}
	}
	current, code := m.schedule(r.Context(), id, action, p, r.Method == "PUT")
	if code == 200 {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(current)
		return
	}
	w.WriteHeader(code)
}

// Wake is used after admission by trusted host schedulers. It does not
// acknowledge business readiness or consume work.
func Wake(ctx context.Context, db *pgxpool.Pool, socket, id string) int {
	m := newManager(socket, "")
	defer m.client.CloseIdleConnections()
	m.db = db
	_, code := m.schedule(ctx, id, "wake", policy{}, false)
	return code
}

func lockSchedule(ctx context.Context, tx pgx.Tx, id string, checkHold bool) (current policy, status int) {
	if _, err := tx.Exec(ctx, "INSERT INTO sandbox_schedule(agent) VALUES($1) ON CONFLICT DO NOTHING", id); err != nil {
		return current, 503
	}
	return lockExistingSchedule(ctx, tx, id, checkHold)
}

func lockExistingSchedule(ctx context.Context, tx pgx.Tx, id string, checkHold bool) (current policy, status int) {
	if tx.QueryRow(ctx, "SELECT idle_seconds,resident FROM sandbox_schedule WHERE agent=$1 FOR UPDATE", id).Scan(&current.Idle, &current.Resident) != nil {
		return current, 503
	}
	if checkHold {
		return current, checkScheduleHold(ctx, tx, id)
	}
	return current, 200
}

// Check after locking the schedule row so a concurrent hold is visible.
func checkScheduleHold(ctx context.Context, tx pgx.Tx, id string) int {
	var held bool
	if tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM sandbox_holds WHERE agent=$1)", id).Scan(&held) != nil {
		return 503
	}
	if held {
		return 409
	}
	return 200
}

func (m *manager) schedule(ctx context.Context, id, action string, p policy, write bool) (current policy, status int) {

	tx, err := m.db.Begin(ctx)
	if err != nil {
		return current, 503
	}
	defer tx.Rollback(context.Background())
	current, status = lockSchedule(ctx, tx, id, action != "stop" && action != "policy")
	if status != 200 {
		return current, status
	}
	c, code := m.inspect(ctx, id)
	if code != 200 {
		return current, code
	}
	if action == "policy" {
		if !write {
			return current, 200
		}
		_, err = tx.Exec(ctx, "UPDATE sandbox_schedule SET idle_seconds=$2,resident=$3 WHERE agent=$1", id, p.Idle, p.Resident)
		code = 204
	} else {
		code, err = m.changeScheduled(ctx, tx, id, c, action)
	}
	if err != nil || tx.Commit(ctx) != nil {
		return current, 503
	}
	return current, code
}

func (m *manager) changeScheduled(ctx context.Context, tx pgx.Tx, id string, c container, action string) (int, error) {
	code := m.change(ctx, id, c, action, resources{})
	if code == 204 {
		_, err := tx.Exec(ctx, "UPDATE sandbox_schedule SET active=$2,touched=clock_timestamp() WHERE agent=$1", id, action != "stop" && action != "rebuild")
		return code, err
	}
	return code, nil
}

const due = "active AND (resident OR touched+idle_seconds*interval '1 second'<=now())"

// Reconcile uses the same row lock as wake and administrative stop. Recheck
// the deadline after acquiring it so a concurrent heartbeat always wins.
func Reconcile(ctx context.Context, db *pgxpool.Pool, socket string) error {
	rows, err := db.Query(ctx, "SELECT agent FROM sandbox_schedule WHERE "+due)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	m := newManager(socket, "")
	defer m.client.CloseIdleConnections()
	for _, id := range ids {
		err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
			var resident bool
			err := tx.QueryRow(ctx, "SELECT resident FROM sandbox_schedule WHERE agent=$1 AND "+due+" FOR UPDATE", id).Scan(&resident)
			if err == pgx.ErrNoRows {
				return nil
			}
			if err != nil {
				return err
			}
			c, code := m.inspect(ctx, id)
			action := "stop"
			if resident {
				action = "wake"
				if c.State.Status == "running" {
					return nil
				}
			}
			if code == 200 {
				code = m.change(ctx, id, c, action, resources{})
			}
			if code == 204 && !resident {
				if _, err = tx.Exec(ctx, "UPDATE sandbox_schedule SET active=false WHERE agent=$1", id); err != nil {
					return err
				}
			}
			_, err = tx.Exec(ctx, "INSERT INTO sandbox_events(agent,action,code) VALUES($1,$2,$3)", id, action, code)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}
