package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"sync"
	"time"

	"github.com/hansonyu183/zagent/internal/freehandhost"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

type Reply struct {
	Code int `json:"code"`
	Data any `json:"data,omitempty"`
}

func (s Queue) Handle(ctx context.Context, agent string, host bool, line []byte) Reply {
	return s.handle(ctx, agent, host, line, execution{})
}

func (s Queue) handle(ctx context.Context, agent string, host bool, line []byte, source execution) Reply {
	q := Request{source: source}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF {
		return Reply{Code: 400}
	}
	data, err := s.run(ctx, agent, host, q)
	switch {
	case err == nil:
		return Reply{200, data}
	case errors.Is(err, invalid), errors.Is(err, governance.Invalid):
		return Reply{Code: 400}
	case errors.Is(err, governance.Forbidden):
		return Reply{Code: 403}
	case errors.Is(err, pgx.ErrNoRows):
		return Reply{Code: 404}
	case errors.Is(err, conflict), errors.Is(err, governance.Conflict):
		return Reply{Code: 409}
	default:
		return Reply{Code: 503}
	}
}

// Serve polls persisted plans, including sleeping Agents. Starting the
// container or attaching a client never implies a successful claim.
func (s Queue) Serve(ctx context.Context, socket string, argv []string) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var workers sync.WaitGroup
	defer workers.Wait()
	var clients, ticking sync.Map
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		rows, err := s.DB.Query(ctx, `SELECT agent FROM scheduler_plans p WHERE next_at<=now()
 AND NOT EXISTS(SELECT FROM scheduler_tool_scope g WHERE (g.agent,g.plan)=(p.agent,p.plan))
 UNION SELECT agent FROM scheduler_batches WHERE state IN ('running','checking')
 OR (state IN ('queued','verify') AND available<=now())`)
		if err != nil {
			log.Print("queue inventory unavailable")
			continue
		}
		agents, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			log.Print("queue inventory interrupted")
			continue
		}
		for _, agent := range agents {
			if _, loaded := ticking.LoadOrStore(agent, true); loaded {
				continue
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer ticking.Delete(agent)
				needed, err := s.run(ctx, agent, true, Request{Action: "tick"})
				if err != nil {
					log.Print("queue unavailable")
					return
				}
				if needed != true {
					return
				}
				id, framework, code := sandbox.OwnedRuntime(ctx, socket, agent)
				if code != 200 {
					return
				}
				src := execution{container: id, freehand: framework == "freehand"}
				if !src.freehand && sandbox.Wake(ctx, s.DB, socket, agent) != 204 {
					log.Print("sandbox wake pending")
					return
				}
				if _, loaded := clients.LoadOrStore(agent, true); loaded {
					if src.freehand {
						// Keep an attached client alive without undoing an explicit stop.
						if _, err := s.DB.Exec(ctx, `UPDATE sandbox_schedule SET touched=clock_timestamp()
 WHERE agent=$1 AND active AND NOT EXISTS(SELECT FROM sandbox_holds WHERE agent=$1)`, agent); err != nil {
							log.Print("task heartbeat unavailable")
						}
					}
					return
				}
				workers.Add(1)
				go func() {
					defer workers.Done()
					defer clients.Delete(agent)
					err := s.serveClient(ctx, socket, agent, src, argv)
					if err != nil && ctx.Err() == nil {
						log.Print("task client unavailable")
					}
				}()
			}()
		}
	}
}

func (s Queue) serveClient(ctx context.Context, socket, agent string, src execution, argv []string) error {
	if src.freehand {
		err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			f, c, err := taskDeployment(ctx, tx, agent)
			if err != nil {
				return err
			}
			if err := Allowed(ctx, tx, agent, Permission); err != nil {
				return err
			}
			argv, src.started, err = f.PrepareClient(ctx, tx, agent, c.AppliedVersion, c.Digest, src.container, argv)
			return err
		})
		if err != nil {
			return err
		}
	}
	// Ordinary clients have no boot wrapper. Only date their attachment
	// once exec has produced the first request.
	source := sync.OnceValue(func() execution {
		if !src.freehand {
			src.started = sandbox.StartedAt(ctx, socket, agent, src.container)
		}
		return src
	})
	return sandbox.ServeClient(ctx, socket, src.container, argv, func(line []byte) (any, error) {
		return s.handle(ctx, agent, false, line, source()), nil
	})
}

func taskDeployment(ctx context.Context, tx pgx.Tx, agent string) (sandbox.FreehandInstaller, governance.Configuration, error) {
	c, err := freehandhost.Applied(ctx, tx, agent)
	if err == nil && c.Framework != "freehand" {
		err = conflict
	}
	return governance.Deployment(c.Framework), c, err
}
