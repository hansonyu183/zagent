package governance

import (
	"context"
	"net/netip"
	"strconv"
	"strings"

	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

type Template struct {
	Name  string            `json:"name"`
	Rules map[string]string `json:"rules"`
}
type Assignment struct {
	Scope    string `json:"scope"`
	Template string `json:"template"`
}

func validScope(scope string) bool {
	kind, id, _ := strings.Cut(scope, ":")
	return scope == "enterprise" || (kind == "department" || kind == "agent") && sandbox.ValidAgentID(id)
}

func resource(key string) bool {
	p := strings.Split(key, ":")
	for _, v := range p {
		if v == "" || strings.TrimSpace(v) != v {
			return false
		}
	}
	switch p[0] {
	case "tool":
		return len(p) == 2
	case "operation":
		return len(p) == 3
	case "document":
		if len(p) < 3 || len(p) > 6 {
			return false
		}
		switch p[len(p)-1] {
		case "read", "create", "update", "delete", "share":
			return true
		}
	case "network":
		if len(p) != 3 {
			return false
		}
		n, err := strconv.ParseUint(p[2], 10, 16)
		return err == nil && n > 0
	}
	return false
}

func SaveTemplate(ctx context.Context, tx pgx.Tx, t Template) (any, error) {
	if !sandbox.ValidAgentID(t.Name) || t.Rules == nil {
		return nil, Invalid
	}
	for k, v := range t.Rules {
		if k == "network" {
			switch v {
			case "offline", "allowlist", "internet", "intranet", "open":
				continue
			}
			return nil, Invalid
		}
		if (strings.HasPrefix(k, "network:") && v == "confirm") || !resource(k) || (v != "allow" && v != "deny" && v != "confirm") {
			return nil, Invalid
		}
	}
	_, err := tx.Exec(ctx, `INSERT INTO gov_templates VALUES($1,$2)
 ON CONFLICT(name) DO UPDATE SET rules=excluded.rules`, t.Name, t.Rules)
	return t, err
}

func Assign(ctx context.Context, tx pgx.Tx, a Assignment) (any, error) {
	if !validScope(a.Scope) {
		return nil, Invalid
	}
	_, err := tx.Exec(ctx, `INSERT INTO gov_assignments VALUES($1,$2)
 ON CONFLICT(scope) DO UPDATE SET template=excluded.template`, a.Scope, a.Template)
	return a, err
}

func scopes(agent, department string) []string {
	keys := []string{"enterprise"}
	if department != "" {
		keys = append(keys, "department:"+department)
	}
	return append(keys, "agent:"+agent)
}

func Effective(ctx context.Context, tx pgx.Tx, t Target) (any, error) {
	return effective(ctx, tx, t.Agent, false)
}

func effective(ctx context.Context, tx pgx.Tx, agent string, requireEnabled bool) (map[string]string, error) {
	var department string
	var enabled bool
	if err := tx.QueryRow(ctx, "SELECT department,enabled FROM gov_agents WHERE id=$1", agent).Scan(&department, &enabled); err != nil {
		return nil, err
	}
	if requireEnabled && !enabled {
		return nil, Forbidden
	}
	rows, err := tx.Query(ctx, `SELECT rules FROM gov_assignments JOIN gov_templates ON name=template
 WHERE scope=ANY($1::text[]) ORDER BY array_position($1,scope)`, scopes(agent, department))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	merged := map[string]string{"network": "allowlist"}
	for rows.Next() {
		var rules map[string]string
		if err := rows.Scan(&rules); err != nil {
			return nil, err
		}
		for k, v := range rules {
			merged[k] = v
		}
	}
	return merged, rows.Err()
}

type Check struct {
	Agent    string `json:"agent"`
	Resource string `json:"resource"`
	IP       string `json:"ip"`
	Peer     bool   `json:"peer"`
}

func decision(rules map[string]string, q Check) string {
	parts := strings.Split(q.Resource, ":")
	value := rules[q.Resource]
	switch parts[0] {
	case "network":
		ip, err := netip.ParseAddr(q.IP)
		if err != nil || q.Peer || !ip.IsGlobalUnicast() {
			return "deny"
		}
		if literal, err := netip.ParseAddr(parts[1]); err == nil && literal.Unmap() != ip.Unmap() {
			return "deny"
		}
		if value == "deny" || rules["network:"+ip.String()+":"+parts[2]] == "deny" {
			return "deny"
		}
		switch rules["network"] {
		case "offline":
			return "deny"
		case "internet":
			if ip.Unmap().IsPrivate() {
				return "deny"
			}
			return "allow"
		case "intranet":
			if !ip.Unmap().IsPrivate() {
				return "deny"
			}
			return "allow"
		case "open":
			return "allow"
		}
		if value == "" {
			value = rules["network:"+ip.String()+":"+parts[2]]
		}
	case "document":
		for i := len(parts) - 2; value == "" && i >= 2; i-- {
			value = rules[strings.Join(parts[:i], ":")+":"+parts[len(parts)-1]]
		}
	case "operation":
		tool := rules["tool:"+parts[1]]
		if tool == "" || tool == "deny" || value == "deny" {
			return "deny"
		}
		if tool == "confirm" || value == "confirm" {
			return "confirm"
		}
		if value == "" {
			return tool
		}
	}
	if value == "" {
		return "deny"
	}
	return value
}

// CheckPolicy evaluates platform policy. A grant never replaces source authorization.
func CheckPolicy(ctx context.Context, tx pgx.Tx, q Check) (any, error) {
	if !resource(q.Resource) {
		return nil, Invalid
	}
	rules, err := effective(ctx, tx, q.Agent, true)
	if err != nil {
		return nil, err
	}
	value := decision(rules, q)
	if value == "deny" {
		return nil, Forbidden
	}
	return map[string]string{"decision": value}, nil
}
