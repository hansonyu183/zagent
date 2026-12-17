// Package employeehost assembles the trusted employee channel outside cmd/oit.
// Build in a workspace with oit-go and the reviewed ZAgent adapter.
package employeehost

import (
	"crypto/ed25519"
	"net/http"
	"path/filepath"

	"github.com/hansonyu183/oit-go/authority"
	"github.com/hansonyu183/zagent/adapters/channel"
	"github.com/hansonyu183/zagent/integrations/oit"
	"github.com/hansonyu183/zagent/integrations/oit/firstsend"
)

type Dispatch func(*http.Request, firstsend.Request) (employee.ChannelReceipt, error)

// Bind fixes the local probe, session authority and presence command at startup.
// The host owns the database, keys, executable and private socket paths.
func Bind(deps employee.Authority, c employee.Channel, binary, socket string) (Dispatch, error) {
	if !filepath.IsAbs(binary) || !filepath.IsAbs(socket) || len(c.PresenceKey) != ed25519.PrivateKeySize || c.Probe == nil || c.DB == nil {
		return nil, authority.ErrUnavailable
	}
	c.Manage = channel.Manage(binary, socket, employee.EntryPending, employee.EntrySleeping, employee.EntryReady)
	return func(r *http.Request, input firstsend.Request) (employee.ChannelReceipt, error) {
		return c.Dispatch(r, deps, input)
	}, nil
}
