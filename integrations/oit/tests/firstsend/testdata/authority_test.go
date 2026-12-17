package httpapi

func testAuthority(h api) Dependencies {
	return Dependencies{SessionKey: h.sessions.key, Authenticator: h.authenticator, Purchases: h.purchases, Routing: h.routing, Reports: h.reports, PartyLedgers: h.partyLedgers, BrowserDirectories: h.browserDirectories}
}
