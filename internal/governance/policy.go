package governance

import (
	"context"
	"maps"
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

// Policy is a read-only view for the trusted tool host and management checks.
type Policy struct {
	Department string
	Templates  []string
	enabled    bool
	rules      map[string]string
}

func (p Policy) AllowsCall(tool string) bool {
	return p.AllowsOperation(tool, "call")
}
func (p Policy) AllowsOperation(tool, operation string) bool {
	q := Check{Resource: "operation:" + tool + ":" + operation}
	return p.enabled && resource(q.Resource) && decision(p.rules, q) == "allow"
}

// AllowsDocument evaluates the same policy snapshot as AllowsCall.
func (p Policy) AllowsDocument(target, action string) bool {
	q := Check{Resource: "document:" + target + ":" + action}
	return p.enabled && resource(q.Resource) && decision(p.rules, q) == "allow"
}

// Policies reads membership and ordered assignments in a single statement.
func Policies(ctx context.Context, tx pgx.Tx, agents []string) (map[string]Policy, error) {
	rows, err := tx.Query(ctx, `SELECT a.id,a.department,a.enabled,t.name,t.rules
 FROM gov_agents a
 CROSS JOIN LATERAL unnest(ARRAY['enterprise','department:'||nullif(a.department,''),'agent:'||a.id]) WITH ORDINALITY AS level(scope,priority)
 LEFT JOIN gov_assignments USING(scope) LEFT JOIN gov_templates t ON t.name=template
 WHERE a.id=ANY($1) ORDER BY a.id,level.priority`, agents)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]Policy)
	for rows.Next() {
		var id, dept string
		var enabled bool
		var template *string
		var rules map[string]string
		if err = rows.Scan(&id, &dept, &enabled, &template, &rules); err != nil {
			return nil, err
		}
		p, ok := result[id]
		if !ok {
			p = Policy{Department: dept, enabled: enabled, rules: map[string]string{"network": "allowlist"}}
		}
		if template != nil {
			p.Templates = append(p.Templates, *template)
			maps.Copy(p.rules, rules)
		}
		result[id] = p
	}
	return result, rows.Err()
}

func Effective(ctx context.Context, tx pgx.Tx, t Target) (any, error) {
	policies, err := Policies(ctx, tx, []string{t.Agent})
	if err != nil {
		return nil, err
	}
	p, ok := policies[t.Agent]
	if !ok {
		return nil, pgx.ErrNoRows
	}
	return p.rules, nil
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
		// Generic API connections never inherit permission to read a new operation.
		if parts[1] == "openapi" && value == "" {
			return "deny"
		}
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
	policies, err := Policies(ctx, tx, []string{q.Agent})
	if err != nil {
		return nil, err
	}
	p := policies[q.Agent]
	if !p.enabled {
		return nil, Forbidden
	}
	value := decision(p.rules, q)
	if value == "deny" {
		return nil, Forbidden
	}
	return map[string]string{"decision": value}, nil
}
