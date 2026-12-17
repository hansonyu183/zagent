package governance

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

type Reservation struct {
	Agent  string `json:"agent"`
	Tokens int64  `json:"tokens"`
}
type Receipt struct {
	ID     string `json:"id"`
	Tokens *int64 `json:"tokens"`
}
type Grant struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Account  string `json:"account"`
	Key      string `json:"key"`
	Version  int64  `json:"version"`
	Model    string `json:"model"`
	Secret   []byte `json:"-"`
}

var Exhausted = errors.New("quota exhausted")

// Reservations count at their maximum until the adapter reports actual consumption.
func (u Usage) evaluate(tokens, rate int64) (string, bool) {
	l := u.Limits
	if l.Concurrent > 0 && u.Concurrent >= l.Concurrent {
		return "concurrent", true
	}
	warning := ""
	for _, p := range []struct {
		name        string
		used, limit Metrics
	}{{"day", u.Day, l.Day}, {"month", u.Month, l.Month}} {
		for _, m := range []struct {
			name               string
			used, limit, delta int64
		}{
			{"cost", p.used.Cost, p.limit.Cost, tokens * rate}, {"tokens", p.used.Tokens, p.limit.Tokens, tokens}, {"requests", p.used.Requests, p.limit.Requests, 1},
		} {
			if m.limit == 0 {
				continue
			}
			reason := p.name + "." + m.name
			if m.delta > m.limit-m.used {
				return "paused:" + reason, true
			}
			if m.used+m.delta == m.limit {
				warning = "paused:" + reason
			}
			if l.Warn > 0 && !strings.HasPrefix(warning, "paused:") && m.used+m.delta >= m.limit/100*l.Warn+(m.limit%100*l.Warn+99)/100 {
				warning = "warning:" + reason
			}
		}
	}
	return warning, false
}

func alert(ctx context.Context, tx pgx.Tx, scope, reason string) error {
	_, err := tx.Exec(ctx, `INSERT INTO gov_alerts(scope,reason) VALUES($1,$2) ON CONFLICT(scope)
 DO UPDATE SET reason=$2,updated=now()`, scope, reason)
	return err
}

// Reserve runs only in the trusted quota gateway. Serialize the shared enterprise
// budget before reading any counters, including in-flight requests in every scope.
func Reserve(ctx context.Context, tx pgx.Tx, r Reservation) (Grant, error) {
	var g Grant
	if r.Tokens <= 0 || r.Tokens > 1e9 {
		return g, Invalid
	}
	if _, err := tx.Exec(ctx, "LOCK TABLE gov_usage IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return g, err
	}
	var department, alternative string
	var rate, lower, threshold int64
	var switched bool
	var sealed []byte
	err := tx.QueryRow(ctx, `SELECT a.department,k.id,k.provider,k.account,k.version,k.sealed,
 m.model,m.rate,m.alternative,m.lower_rate,m.switch_at,m.switched
 FROM gov_agents a JOIN gov_models m ON m.agent=a.id JOIN gov_keys k ON k.id=m.key_id
 WHERE a.id=$1 AND a.enabled AND k.sealed IS NOT NULL FOR UPDATE OF a,m FOR SHARE OF k`, r.Agent).
		Scan(&department, &g.Key, &g.Provider, &g.Account, &g.Version, &sealed, &g.Model, &rate, &alternative, &lower, &threshold, &switched)
	if errors.Is(err, pgx.ErrNoRows) {
		return g, Forbidden
	}
	if err != nil {
		return g, err
	}
	levels := scopes(r.Agent, department)
	counters := make([]Usage, len(levels))
	for i, level := range levels {
		counters[i], err = usage(ctx, tx, level)
		if err != nil {
			return g, err
		}
	}
	own := counters[len(levels)-1]
	change := !switched && threshold > 0 && own.Day.Cost >= threshold
	if change && own.Concurrent > 0 {
		return g, Conflict
	}
	if switched || change {
		g.Model, rate = alternative, lower
	}
	alerts := make([]string, len(levels))
	for i, level := range levels {
		reason, denied := counters[i].evaluate(r.Tokens, rate)
		alerts[i] = reason
		if denied {
			if err := alert(ctx, tx, level, reason); err != nil {
				return g, err
			}
			return g, Exhausted
		}
	}
	box, err := vault()
	if err != nil {
		return g, err
	}
	n := box.NonceSize()
	if len(sealed) < n {
		return g, Conflict
	}
	g.Secret, err = box.Open(nil, sealed[:n], sealed[n:], []byte(g.Key))
	if err != nil {
		return g, err
	}
	if change {
		if _, err = tx.Exec(ctx, "UPDATE gov_models SET switched=true WHERE agent=$1", r.Agent); err != nil {
			return g, err
		}
	}
	for i, level := range levels {
		reason := alerts[i]
		if reason != counters[i].Alert {
			if err := alert(ctx, tx, level, reason); err != nil {
				return g, err
			}
		}
	}
	err = tx.QueryRow(ctx, `INSERT INTO gov_usage(agent,department,key_id,version,model,rate,tokens)
 VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id::text`, r.Agent, department, g.Key, g.Version, g.Model, rate, r.Tokens).Scan(&g.ID)
	return g, err
}

func Settle(ctx context.Context, tx pgx.Tx, r Receipt) error {
	if r.Tokens == nil {
		return Invalid
	}
	tag, err := tx.Exec(ctx, `UPDATE gov_usage SET tokens=$2,active=false
 WHERE id=$1 AND active AND $2 BETWEEN 0 AND tokens`, r.ID, *r.Tokens)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return Conflict
	}
	return nil
}
