package governance

import (
	"context"
	_ "embed"
	"errors"
	"strings"

	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

//go:embed schema.sql
var Schema string

var (
	Invalid   = errors.New("invalid configuration")
	Conflict  = errors.New("conflict")
	Forbidden = errors.New("denied")
)

type Agent struct {
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	Department string `json:"department"`
	Owner      string `json:"owner"`
	Channel    string `json:"channel"`
	Subject    string `json:"subject"`
	Enabled    bool   `json:"enabled"`
}
type Target struct {
	Agent string `json:"agent"`
}
type Activation struct {
	Agent   string `json:"agent"`
	Enabled *bool  `json:"enabled"`
}

func Create(ctx context.Context, tx pgx.Tx, a Agent) (any, error) {
	if (a.Kind != "user" && a.Kind != "dedicated") || (a.Kind == "dedicated") != (a.Owner != "") || !sandbox.ValidAgentID(a.ID) || a.Enabled || a.Department != "" && !sandbox.ValidAgentID(a.Department) || a.Owner != "" && a.Channel != "" || !validChannel(a.Channel, a.Subject) {
		return nil, Invalid
	}
	if a.Owner != "" {
		if a.Department == "" {
			return nil, Invalid
		}
		var owner bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM gov_agents WHERE id=$1 AND owner_id IS NULL)", a.Owner).Scan(&owner); err != nil {
			return nil, err
		}
		if !owner {
			return nil, Invalid
		}
	}
	_, err := tx.Exec(ctx, `INSERT INTO gov_agents(id,department,owner_id,channel,subject)
 VALUES($1,$2,nullif($3,''),nullif($4,''),nullif($5,''))`, a.ID, a.Department, a.Owner, a.Channel, a.Subject)
	return a, err
}

func List(ctx context.Context, tx pgx.Tx, _ struct{}) (any, error) {
	rows, err := tx.Query(ctx, `SELECT CASE WHEN owner_id IS NULL THEN 'user' ELSE 'dedicated' END,id,department,coalesce(owner_id,''),coalesce(channel,''),coalesce(subject,''),enabled FROM gov_agents ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Agent])
}

func Activate(ctx context.Context, tx pgx.Tx, q Activation) (any, error) {
	if q.Enabled == nil {
		return nil, Invalid
	}
	tag, err := tx.Exec(ctx, "UPDATE gov_agents SET enabled=$2 WHERE id=$1", q.Agent, *q.Enabled)
	if err == nil && tag.RowsAffected() == 0 {
		return nil, pgx.ErrNoRows
	}
	return q, err
}

type Department struct {
	Agent      string `json:"agent"`
	Department string `json:"department"`
}

func SetDepartment(ctx context.Context, tx pgx.Tx, q Department) (any, error) {
	if !sandbox.ValidAgentID(q.Department) {
		return nil, Invalid
	}
	tag, err := tx.Exec(ctx, "UPDATE gov_agents SET department=$2 WHERE id=$1", q.Agent, q.Department)
	if err == nil && tag.RowsAffected() == 0 {
		return nil, pgx.ErrNoRows
	}
	return q, err
}

type ChannelBinding struct {
	Agent   string  `json:"agent"`
	Channel *string `json:"channel"`
	Subject *string `json:"subject"`
}

func validChannel(channel, subject string) bool {
	return channel == "" && subject == "" || sandbox.ValidAgentID(channel) && subject != "" && strings.TrimSpace(subject) == subject
}

// Explicit empty strings unlink. A missing field must never clear an account.
func SetChannel(ctx context.Context, tx pgx.Tx, q ChannelBinding) (any, error) {
	if q.Channel == nil || q.Subject == nil || !validChannel(*q.Channel, *q.Subject) {
		return nil, Invalid
	}
	tag, err := tx.Exec(ctx, "UPDATE gov_agents SET channel=nullif($2,''),subject=nullif($3,'') WHERE id=$1 AND owner_id IS NULL AND NOT enabled", q.Agent, *q.Channel, *q.Subject)
	if err == nil && tag.RowsAffected() == 0 {
		return nil, Conflict
	}
	return q, err
}
