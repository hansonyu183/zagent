package governance

import "testing"

func TestExplicitAPIGrant(t *testing.T) {
	p := Policy{enabled: true, rules: map[string]string{"tool:openapi": "allow", "tool:files": "allow"}}
	if p.AllowsCall("openapi") || !p.AllowsCall("files") {
		t.Fatal("unexpected default")
	}
	p.rules["operation:openapi:call"] = "allow"
	if !p.AllowsCall("openapi") || p.AllowsOperation("openapi", "inventory.read") {
		t.Fatal("missing operation")
	}
	p.rules["operation:openapi:inventory.read"] = "allow"
	if !p.AllowsOperation("openapi", "inventory.read") || p.AllowsOperation("openapi", "orders.read") {
		t.Fatal("wrong scope")
	}
	p.rules["tool:openapi"] = "confirm"
	if p.AllowsOperation("openapi", "inventory.read") {
		t.Fatal("confirmation bypass")
	}
}
