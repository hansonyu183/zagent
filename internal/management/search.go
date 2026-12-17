package management

import (
	"context"
	"net/http"
	"strings"

	hostapi "github.com/hansonyu183/zagent/internal/endpoint"
	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/oit"
)

// SearchHistory runs on the trusted host. Recheck the target partition and
// current source permissions for every search, including administrator calls.
type SearchHistory func(ctx context.Context, target string, self oit.Identity, admin bool, term string) ([]hostapi.HistoryHit, error)

func (s *service) search(w http.ResponseWriter, r *http.Request, target string, self oit.Identity, admin bool) (any, error) {
	var query struct {
		Term string `json:"term"`
	}
	if !decodeJSON(w, r, 4096, &query) || strings.TrimSpace(query.Term) == "" || strings.ContainsRune(query.Term, 0) {
		return nil, governance.Invalid
	}
	if s.searchHistory == nil {
		return nil, errReaderUnavailable
	}
	hits, err := s.searchHistory(r.Context(), target, self, admin, query.Term)
	if err != nil {
		return nil, err
	}
	if hits == nil {
		hits = []hostapi.HistoryHit{}
	}
	return map[string]any{"hits": hits}, nil
}
