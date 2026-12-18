package oit

import (
	"context"
	"time"
	"unicode/utf8"
)

type PayableFilters struct {
	Supplier   string `json:"supplier"`
	DueThrough string `json:"due_through"`
}

// InitializePayables never returns default parameters or authorizes an export.
func (s *Service) InitializePayables(ctx context.Context, p BrowserSession) error {
	if p.Revision == "" {
		return ErrDenied
	}
	if err := s.CheckBrowser(ctx, p); err != nil {
		return err
	}
	if err := s.checkReport(ctx, p, p.Revision); err != nil {
		return err
	}
	return s.active(ctx, p.Agent, []string{p.Ledger})
}
func (s *Service) checkReport(ctx context.Context, p BrowserSession, expected string) error {
	var init struct{ Revision string }
	if err := s.browser(ctx, p, "rep_ds/ds_ds_012/initialize", &init); err != nil {
		return err
	}
	if init.Revision == "" || expected != "" && init.Revision != expected {
		return ErrDenied
	}
	return nil
}

func (f PayableFilters) Valid() bool {
	day, err := time.Parse(time.DateOnly, f.DueThrough)
	return err == nil && time.Date(day.Year(), day.Month()-3, 1, 0, 0, 0, 0, time.UTC).Year() > 0 &&
		utf8.ValidString(f.Supplier) && validCode(f.Supplier, 16)
}
