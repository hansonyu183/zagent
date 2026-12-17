// Package toolkit manages pinned tool deployments. Tool input goes only to toolhost.
package toolkit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
)

var (
	invalid     = errors.New("invalid request")
	denied      = errors.New("not authorized")
	conflict    = errors.New("deployment conflict")
	unavailable = errors.New("runtime unavailable")
	dependency  = errors.New("dependency or health check failed")
	identifier  = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,62}$")
)

// Directory is a read-only projection supplied by the trusted host.
// Secrets are never serialized into the catalog, database or container config.
type Directory map[string]Principal
type Principal struct {
	Department  string
	Templates   []string
	TokenSHA256 string
	Keys        map[string]string
}

func readDirectory(path string) (Directory, error) {
	var d Directory
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &d) != nil {
		return nil, unavailable
	}
	seen := map[string]bool{}
	for id, p := range d {
		token, err := hex.DecodeString(p.TokenSHA256)
		if !identifier.MatchString(id) || err != nil || len(token) != sha256.Size || seen[string(token)] {
			return nil, unavailable
		}
		seen[string(token)] = true
	}
	return d, nil
}

func (d Directory) resolve(targets []string) ([]string, error) {
	if len(targets) == 0 {
		return nil, invalid
	}
	selected := map[string]bool{}
	for _, target := range targets {
		kind, value, _ := strings.Cut(target, ":")
		if !identifier.MatchString(value) {
			return nil, invalid
		}
		matched := false
		for id, p := range d {
			if (kind == "agent" && id == value) || (kind == "department" && p.Department == value) || (kind == "template" && slices.Contains(p.Templates, value)) {
				selected[id] = true
				matched = true
			}
		}
		if !matched {
			return nil, invalid
		}
	}
	ids := make([]string, 0, len(selected))
	for id := range selected {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}
