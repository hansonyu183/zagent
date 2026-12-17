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
	case errors.Is(err, conflict):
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
 AND NOT EXISTS(SELECT FROM scheduler_ab_scope g WHERE (g.agent,g.plan)=(p.agent,p.plan))
 UNION SELECT coalesce(executor,agent) FROM scheduler_batches WHERE state IN ('running','checking')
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
				if sandbox.Wake(ctx, s.DB, socket, agent) != 204 {
					log.Print("sandbox wake pending")
					return
				}
				if _, loaded := clients.LoadOrStore(agent, true); loaded {
					return
				}
				workers.Add(1)
				go func() {
					defer workers.Done()
					defer clients.Delete(agent)
					id, code := sandbox.OwnedID(ctx, socket, agent)
					if code != 200 {
						return
					}
					// Inspect after exec has produced a request. A restart between
					// resolving the ID and attaching must not backdate a new claim.
					source := sync.OnceValue(func() execution {
						return execution{id, sandbox.StartedAt(ctx, socket, agent, id)}
					})
					err := sandbox.ServeClient(ctx, socket, id, argv, func(line []byte) (any, error) {
						return s.handle(ctx, agent, false, line, source()), nil
					})
					if err != nil && ctx.Err() == nil {
						log.Print("task client unavailable")
					}
				}()
			}()
		}
	}
}
