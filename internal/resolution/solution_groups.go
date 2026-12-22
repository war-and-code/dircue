package resolution

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/projects"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func solutionPath(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".sln", ".slnx", ".slnf":
		return true
	}
	return false
}
func buildSolutionGroups(files []AdapterFile, units []Unit, limits AdapterLimits) []mapdoc.SolutionGroup {
	limits = limits.Normalized()
	byPath := map[string]AdapterFile{}
	unitByMember := map[string]string{}
	for _, u := range units {
		if u.Ecosystem == "nuget" {
			for _, m := range u.Members {
				unitByMember[m] = u.ID
			}
		}
	}
	for _, f := range files {
		if !ValidPath(f.Path) {
			continue
		}
		if old, ok := byPath[f.Path]; ok && (old.Status != f.Status || old.SHA256 != f.SHA256) {
			f.Status = "changed"
			f.SHA256 = ""
			f.Data = nil
		}
		byPath[f.Path] = f
	}
	var paths []string
	for p := range byPath {
		if solutionPath(p) {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	if len(paths) > limits.MaxFiles {
		paths = paths[:limits.MaxFiles]
	}
	var out []mapdoc.SolutionGroup
	work := 0
	bytes := int64(0)
	for _, name := range paths {
		f := byPath[name]
		g := mapdoc.SolutionGroup{Version: "1", Path: name, Status: "complete", Members: []mapdoc.SolutionMember{}, Reasons: []string{}}
		sum := sha256.Sum256(f.Data)
		if f.Status != "complete" || int64(len(f.Data)) > projects.MaxManifestBytes || f.SHA256 != hex.EncodeToString(sum[:]) || bytes+int64(len(f.Data)) > limits.MaxBytes {
			g.Status = "partial"
			g.Reasons = append(g.Reasons, "solution_uninspected")
			out = append(out, g)
			continue
		}
		bytes += int64(len(f.Data))
		g.SHA256 = f.SHA256
		d := projects.ParseDotnet(name, f.Data)
		if len(d.Diagnostics) > 0 || len(d.Projects) != 1 {
			g.Status = "partial"
			g.Reasons = append(g.Reasons, "solution_parse_incomplete")
		}
		if limits.SourceIncomplete {
			g.Status = "partial"
			g.Reasons = append(g.Reasons, "inventory_incomplete")
		}
		if _, ok := limits.Omitted["nuget"]; ok {
			g.Status = "partial"
			g.Reasons = append(g.Reasons, "inventory_incomplete")
		}
		seen := map[string]bool{}
		for _, p := range d.Projects {
			for _, ref := range p.References {
				work++
				if work > limits.Work {
					g.Status = "partial"
					g.Reasons = append(g.Reasons, "solution_limit")
					break
				}
				if ref.Kind == "solution-filter-base" {
					if ref.State == "declared" && ValidPath(ref.Target) {
						g.Base = ref.Target
						if _, ok := byPath[ref.Target]; !ok {
							g.Status = "partial"
							g.Reasons = append(g.Reasons, "solution_base_uninspected")
						}
					} else {
						g.Status = "partial"
						g.Reasons = append(g.Reasons, "solution_reference_unresolved")
					}
					continue
				}
				if ref.Kind != "solution-member" {
					continue
				}
				if ref.State != "declared" || !ValidPath(ref.Target) {
					g.Status = "partial"
					g.Reasons = append(g.Reasons, "solution_reference_unresolved")
					continue
				}
				if seen[ref.Target] {
					g.Status = "partial"
					g.Reasons = append(g.Reasons, "duplicate_solution_member")
					continue
				}
				seen[ref.Target] = true
				kind := "other"
				switch strings.ToLower(path.Ext(ref.Target)) {
				case ".csproj", ".fsproj", ".vbproj":
					kind = "managed"
				case ".vcxproj":
					kind = "mixed"
				}
				m := mapdoc.SolutionMember{Path: ref.Target, Kind: kind, Status: "uninspected", Unit: unitByMember[ref.Target]}
				if f, ok := byPath[ref.Target]; ok && f.Status == "complete" {
					m.Status = "observed"
				} else {
					g.Status = "partial"
					g.Reasons = append(g.Reasons, "solution_member_uninspected")
				}
				if kind == "managed" && m.Unit == "" {
					g.Status = "partial"
					g.Reasons = append(g.Reasons, "solution_unit_unassigned")
				}
				if m.Status != "observed" {
					m.Unit = ""
				}
				if kind == "mixed" {
					g.Status = "partial"
					g.Reasons = append(g.Reasons, "mixed_project_unmodeled")
				}
				g.Members = append(g.Members, m)
			}
		}
		sort.Slice(g.Members, func(i, j int) bool { return g.Members[i].Path < g.Members[j].Path })
		g.Reasons = unique(g.Reasons)
		out = append(out, g)
	}
	byGroup := map[string]*mapdoc.SolutionGroup{}
	for i := range out {
		byGroup[out[i].Path] = &out[i]
	}
	for i := range out {
		g := &out[i]
		if strings.EqualFold(path.Ext(g.Path), ".slnf") {
			base := byGroup[g.Base]
			if base == nil || base.Status != "complete" || strings.EqualFold(path.Ext(g.Base), ".slnf") {
				g.Status = "partial"
				g.Reasons = append(g.Reasons, "solution_base_uninspected")
			} else {
				for _, m := range g.Members {
					if _, found := slices.BinarySearchFunc(base.Members, m.Path, func(m mapdoc.SolutionMember, p string) int { return strings.Compare(m.Path, p) }); !found {
						g.Status = "partial"
						g.Reasons = append(g.Reasons, "filter_member_unconfirmed")
					}
				}
			}
			g.Reasons = unique(g.Reasons)
		}
	}
	return out
}

func annotateMixedSolutionUnits(units []Unit, groups []mapdoc.SolutionGroup) {
	byID := map[string]*Unit{}
	for i := range units {
		byID[units[i].ID] = &units[i]
	}
	for _, g := range groups {
		mixed := false
		for _, m := range g.Members {
			if m.Kind == "mixed" {
				mixed = true
				break
			}
		}
		if !mixed {
			continue
		}
		for _, m := range g.Members {
			if u := byID[m.Unit]; u != nil {
				u.Conditions = append(u.Conditions, mapdoc.ResolutionCondition{Path: g.Path, Code: "solution_mixed_project_unmodeled", State: "observed"})
			}
		}
	}
}
