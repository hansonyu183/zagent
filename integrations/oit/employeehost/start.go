package employeehost

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"

	"github.com/hansonyu183/oit-go/authority"
	"github.com/hansonyu183/oit-go/cmd/oit/httpapi"
	"github.com/hansonyu183/zagent/adapters/channel"
	"github.com/hansonyu183/zagent/integrations/oit"
	"github.com/hansonyu183/zagent/integrations/oit/firstsend"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

type settings struct {
	MappingDSN, PlatformDSN, InboxDSN string
	MessageSeed, PresenceSeed         []byte
	MessagePublicKey                  ed25519.PublicKey
	PresenceBinary, PresenceSocket    string
}

// Serve runs only in the trusted employee build. The parent supplies one
// connected Unix socket, never an address, HTTP listener or management token.
func Serve(ctx context.Context, deps httpapi.Dependencies, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return authority.ErrUnavailable
	}
	defer f.Close()
	info, err := f.Stat()
	var cfg settings
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || dec.Decode(&cfg) != nil || dec.Decode(new(any)) != io.EOF ||
		cfg.MappingDSN == "" || cfg.PlatformDSN == "" || cfg.InboxDSN == "" ||
		cfg.PlatformDSN == cfg.InboxDSN || cfg.MappingDSN == cfg.InboxDSN || cfg.MappingDSN == cfg.PlatformDSN ||
		len(cfg.MessageSeed) != ed25519.SeedSize || len(cfg.PresenceSeed) != ed25519.SeedSize {
		return authority.ErrUnavailable
	}
	pool, err := pgxpool.New(ctx, cfg.MappingDSN)
	if err != nil {
		return authority.ErrUnavailable
	}
	defer pool.Close()
	mapping := stdlib.OpenDBFromPool(pool)
	defer mapping.Close()
	platform, err := pgxpool.New(ctx, cfg.PlatformDSN)
	if err != nil {
		return authority.ErrUnavailable
	}
	defer platform.Close()
	inbox, err := pgxpool.New(ctx, cfg.InboxDSN)
	if err != nil {
		return authority.ErrUnavailable
	}
	defer inbox.Close()
	dispatch, err := bindFreehand(deps, cfg, mapping, platform, inbox)
	if err != nil {
		return err
	}
	conn, err := net.FileConn(os.Stdin)
	if err != nil {
		return authority.ErrUnavailable
	}
	defer conn.Close()
	if _, ok := conn.(*net.UnixConn); !ok {
		return authority.ErrUnavailable
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	in, out := json.NewDecoder(conn), json.NewEncoder(conn)
	in.DisallowUnknownFields()
	for {
		var q struct {
			Ledger, Token, CSRFToken string
			Input                    firstsend.Request
		}
		if err := in.Decode(&q); err != nil {
			if err == io.EOF || ctx.Err() != nil {
				return nil
			}
			return authority.ErrInvalidInput
		}
		r := (&http.Request{Method: http.MethodPost, Header: make(http.Header)}).WithContext(ctx)
		r.Header.Set("X-OIT-Ledger", q.Ledger)
		r.Header.Set("Authorization", "Bearer "+q.Token)
		r.Header.Set("X-CSRF-Token", q.CSRFToken)
		receipt, err := dispatch(r, q.Input)
		result := struct {
			employee.ChannelReceipt
			Error string `json:"error,omitempty"`
		}{ChannelReceipt: receipt}
		switch {
		case err == nil:
		case errors.Is(err, employee.ErrEntryPending):
			result.Error = "pending"
		case errors.Is(err, channel.ErrDenied) || errors.Is(err, authority.ErrForbidden) || errors.Is(err, authority.ErrUnauthenticated):
			result.Error = "denied"
		case errors.Is(err, authority.ErrConflict):
			result.Error = "conflict"
		case errors.Is(err, authority.ErrInvalidInput):
			result.Error = "invalid"
		default:
			result.Error = "unconfirmed"
		}
		if out.Encode(result) != nil {
			return authority.ErrUnavailable
		}
	}
}
