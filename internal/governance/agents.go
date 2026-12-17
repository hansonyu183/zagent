package governance

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"strings"

	"github.com/hansonyu183/zagent/internal/oit"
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
	Kind       oit.Kind `json:"kind"`
	ID         string   `json:"id"`
	Department string   `json:"department"`
	Owner      string   `json:"owner"`
	Ledger     string   `json:"ledger"`
	Operator   string   `json:"operator"`
	Enabled    bool     `json:"enabled"`
}
type Target struct {
	Agent string `json:"agent"`
}
type Activation struct {
	Agent   string `json:"agent"`
	Enabled *bool  `json:"enabled"`
}

type Directory struct{ Identities *oit.Service }

func (d Directory) Create(ctx context.Context, tx pgx.Tx, a Agent) (any, error) {
	if (a.Kind != oit.User && a.Kind != oit.Dedicated) || (a.Kind == oit.Dedicated) != (a.Owner != "") || !sandbox.ValidAgentID(a.ID) || a.Enabled || a.Department != "" && !sandbox.ValidAgentID(a.Department) ||
		(a.Ledger == "") != (a.Operator == "") || strings.TrimSpace(a.Operator) != a.Operator {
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
	_, err := tx.Exec(ctx, `INSERT INTO gov_agents(id,department,owner_id,ledger,operator)
 VALUES($1,$2,nullif($3,''),nullif($4,''),nullif($5,''))`, a.ID, a.Department, a.Owner, a.Ledger, a.Operator)
	if err != nil || a.Ledger == "" {
		return a, err
	}
	return a, d.reserve(ctx, a.ID, oit.Identity{Ledger: a.Ledger, Operator: a.Operator}, a.Kind)
}

type Association struct {
	Agent    string `json:"agent"`
	Ledger   string `json:"ledger"`
	Operator string `json:"operator"`
}

func (d Directory) Associate(ctx context.Context, tx pgx.Tx, q Association) (any, error) {
	if q.Ledger == "" || q.Operator == "" || strings.TrimSpace(q.Operator) != q.Operator {
		return nil, Invalid
	}
	var kind oit.Kind
	err := tx.QueryRow(ctx, `UPDATE gov_agents SET ledger=$2,operator=$3 WHERE id=$1 AND ledger IS NULL AND NOT enabled
 RETURNING CASE WHEN owner_id IS NULL THEN 'user' ELSE 'dedicated' END`, q.Agent, q.Ledger, q.Operator).Scan(&kind)
	if err != nil {
		return nil, err
	}
	return q, d.reserve(ctx, q.Agent, oit.Identity{Ledger: q.Ledger, Operator: q.Operator}, kind)
}

func (d Directory) reserve(ctx context.Context, agent string, id oit.Identity, kind oit.Kind) error {
	prior, err := d.Identities.Lookup(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = d.Identities.Reserve(ctx, oit.Binding{Agent: agent, Identity: id}, kind, true)
	} else if err == nil && (prior.Agent != agent || prior.Kind != kind) {
		return Conflict
	}
	return err
}

func List(ctx context.Context, tx pgx.Tx, _ struct{}) (any, error) {
	rows, err := tx.Query(ctx, `SELECT CASE WHEN owner_id IS NULL THEN 'user' ELSE 'dedicated' END,id,department,coalesce(owner_id,''),coalesce(ledger,''),coalesce(operator,''),enabled FROM gov_agents ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Agent])
}

type Operator struct {
	ID string `json:"user_id"`
}

// Sync creates candidates only. A unit ID is not an employee's department.
func (d Directory) Sync(ctx context.Context, tx pgx.Tx, ledger string, operators []Operator) (any, error) {
	created := int64(0)
	for _, op := range operators {
		if op.ID == "" {
			return nil, Invalid
		}
		var id string
		prior, err := d.Identities.Lookup(ctx, oit.Identity{Ledger: ledger, Operator: op.ID})
		if err == nil {
			if prior.Kind == oit.Dedicated {
				continue
			}
			id = prior.Agent
		} else if errors.Is(err, pgx.ErrNoRows) {
			id = fmt.Sprintf("oit-%x", sha256.Sum256([]byte(ledger+"\x00"+op.ID)))[:36]
		} else {
			return nil, err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO gov_agents(id,department,ledger,operator) VALUES($1,'',$2,$3)
 ON CONFLICT DO NOTHING`, id, ledger, op.ID)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() != 0 && prior.Agent == "" {
			if err := d.Identities.Reserve(ctx, oit.Binding{Agent: id, Identity: oit.Identity{Ledger: ledger, Operator: op.ID}}, oit.User, true); err != nil {
				return nil, err
			}
		}
		created += tag.RowsAffected()
	}
	return map[string]int64{"created": created}, nil
}

func (d Directory) Activate(ctx context.Context, tx pgx.Tx, q Activation) (any, error) {
	if q.Enabled == nil {
		return nil, Invalid
	}
	var id oit.Identity
	var dedicated bool
	err := tx.QueryRow(ctx, `SELECT coalesce(ledger,''),coalesce(operator,''),owner_id IS NOT NULL
 FROM gov_agents WHERE id=$1 FOR UPDATE`, q.Agent).Scan(&id.Ledger, &id.Operator, &dedicated)
	if err != nil {
		return nil, err
	}
	if *q.Enabled && (!dedicated || id.Ledger != "") {
		if id.Ledger == "" {
			return nil, Forbidden
		}
		owner, err := d.Identities.Lookup(ctx, id)
		if err != nil {
			return nil, err
		}
		if !owner.Bound || owner.Agent != q.Agent || (owner.Kind == oit.Dedicated) != dedicated {
			return nil, Forbidden
		}
	}
	_, err = tx.Exec(ctx, "UPDATE gov_agents SET enabled=$2 WHERE id=$1", q.Agent, *q.Enabled)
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
