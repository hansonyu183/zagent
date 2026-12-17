package governance

// AllowsLookup gates DNS only. CheckPolicy must still authorize the resolved
// address and port against current policy before opening a connection.
func (p Policy) AllowsLookup(resource string) bool {
	mode, rule := p.rules["network"], p.rules[resource]
	return p.enabled && mode != "offline" && rule != "deny" && (mode != "allowlist" || rule == "allow")
}
