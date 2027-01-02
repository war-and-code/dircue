package mapdoc

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
)

// SolutionGroup records static solution membership, separate from restore units.
type SolutionGroup struct {
	Version string           `json:"version"`
	Path    string           `json:"path"`
	SHA256  string           `json:"sha256,omitempty"`
	Status  string           `json:"status"`
	Base    string           `json:"base,omitempty"`
	Members []SolutionMember `json:"members"`
	Reasons []string         `json:"reasons"`
}
type SolutionMember struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Unit   string `json:"unit,omitempty"`
	Status string `json:"status"`
}

func normalizeSolutionGroups(groups []SolutionGroup) {
	for i := range groups {
		g := &groups[i]
		slices.Sort(g.Reasons)
		g.Reasons = slices.Compact(g.Reasons)
		slices.SortFunc(g.Members, func(a, b SolutionMember) int { return strings.Compare(a.Path, b.Path) })
	}
	slices.SortFunc(groups, func(a, b SolutionGroup) int { return strings.Compare(a.Path, b.Path) })
}
func validateSolutionGroups(groups []SolutionGroup, units []ResolutionUnit) error {
	if len(groups) > 16384 {
		return fmt.Errorf("too many solution groups")
	}
	known := map[string]ResolutionUnit{}
	for _, u := range units {
		known[u.ID] = u
	}
	bases := map[string]map[string]bool{}
	for _, g := range groups {
		if g.Status != "complete" || strings.EqualFold(path.Ext(g.Path), ".slnf") {
			continue
		}
		members := map[string]bool{}
		for _, m := range g.Members {
			members[m.Path] = true
		}
		bases[g.Path] = members
	}
	seen := map[string]bool{}
	for _, g := range groups {
		ext := strings.ToLower(path.Ext(g.Path))
		if seen[g.Path] || !resolutionFilePath(g.Path) || (ext != ".sln" && ext != ".slnx" && ext != ".slnf") || g.Version != "1" || (g.Status != "complete" && g.Status != "partial") || g.Members == nil || g.Reasons == nil || len(g.Members) > resolutionrules.MaxSolutionMembers {
			return fmt.Errorf("invalid solution group")
		}
		seen[g.Path] = true
		var digest [32]byte
		if g.SHA256 != "" && !decodeResolutionHex(g.SHA256, &digest) || g.Status == "complete" && (g.SHA256 == "" || len(g.Reasons) > 0) {
			return fmt.Errorf("invalid solution digest")
		}
		if g.Base != "" && (!resolutionFilePath(g.Base) || ext != ".slnf") {
			return fmt.Errorf("invalid solution base")
		}
		if ext == ".slnf" && g.Status == "complete" && bases[g.Base] == nil {
			return fmt.Errorf("unconfirmed solution base")
		}
		seenMembers := map[string]bool{}
		for _, m := range g.Members {
			if !resolutionFilePath(m.Path) || seenMembers[m.Path] || !slices.Contains([]string{"managed", "mixed", "other"}, m.Kind) || !slices.Contains([]string{"observed", "uninspected"}, m.Status) {
				return fmt.Errorf("invalid solution member")
			}
			if g.Status == "complete" && (m.Status != "observed" || m.Kind == "mixed" || m.Kind == "managed" && m.Unit == "" || ext == ".slnf" && !bases[g.Base][m.Path]) {
				return fmt.Errorf("unconfirmed solution membership")
			}
			expectedKind := "other"
			switch strings.ToLower(path.Ext(m.Path)) {
			case ".csproj", ".fsproj", ".vbproj":
				expectedKind = "managed"
			case ".vcxproj":
				expectedKind = "mixed"
			}
			if m.Kind != expectedKind {
				return fmt.Errorf("invalid solution member kind")
			}
			seenMembers[m.Path] = true
			if m.Unit != "" {
				u, ok := known[m.Unit]
				if !ok || u.Ecosystem != "nuget" || !slices.Contains(u.Members, m.Path) || m.Status != "observed" {
					return fmt.Errorf("invalid solution unit")
				}
			}
		}
	}
	return nil
}
