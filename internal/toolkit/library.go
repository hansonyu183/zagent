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

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/sandbox"
)

var (
	unauthenticated = errors.New("invalid identity")
	invalid         = errors.New("invalid request")
	denied          = errors.New("not authorized")
	conflict        = errors.New("deployment conflict")
	unavailable     = errors.New("runtime unavailable")
	dependency      = errors.New("dependency or health check failed")
	identifier      = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,62}$")
)

// The file supplies credentials only. Governance supplies policy after authentication.
// Secrets are never serialized into the catalog, database or container config.
type Directory map[string]Principal
type Principal struct {
	policy          governance.Policy
	TokenSHA256     string
	Keys            map[string]string
	NextcloudWriter *CloudWriter
}

func (p Principal) allows(tool string) bool {
	if tool == Nextcloud && (p.NextcloudWriter == nil || !slices.ContainsFunc(p.NextcloudWriter.Targets, func(t string) bool { return p.NextcloudWriter.destination(t) != "" })) {
		return false
	}
	return p.policy.AllowsCall(tool) && len(p.Keys[tool]) >= 32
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
		if !sandbox.ValidAgentID(id) || err != nil || len(token) != sha256.Size || seen[string(token)] {
			return nil, unavailable
		}
		seen[string(token)] = true
		p.TokenSHA256 = strings.ToLower(p.TokenSHA256)
		d[id] = p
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
			if (kind == "agent" && id == value) || (kind == "department" && p.policy.Department == value) || (kind == "template" && slices.Contains(p.policy.Templates, value)) {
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
