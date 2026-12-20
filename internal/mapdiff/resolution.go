package mapdiff

import (
	"slices"

	"github.com/war-and-code/dircue/pkg/mapdoc"
)

// UnitComparison concerns observed local inputs. It makes no assertion about
// the freshness of external artifacts or an effective dependency graph.
type UnitComparison struct {
	Units      []UnitChange                  `json:"units"`
	Unmappable []mapdoc.ResolutionUnassigned `json:"unmappable"`
	Uncertain  bool                          `json:"uncertain"`
	Reason     string                        `json:"reason,omitempty"`
}
type UnitChange struct {
	ID     string        `json:"id"`
	Status string        `json:"status"`
	Inputs []InputChange `json:"inputs"`
	Reason string        `json:"reason,omitempty"`
}
type InputChange struct {
	Path      string   `json:"path"`
	Status    string   `json:"status"`
	BaseRoles []string `json:"base_roles,omitempty"`
	HeadRoles []string `json:"head_roles,omitempty"`
}

func indexUnits(r *mapdoc.ResolutionReport) map[string]mapdoc.ResolutionUnit {
	m := make(map[string]mapdoc.ResolutionUnit)
	if r != nil {
		for _, u := range r.Units {
			m[u.ID] = u
		}
	}
	return m
}

func inputIndex(u mapdoc.ResolutionUnit) map[string]mapdoc.ResolutionInput {
	m := make(map[string]mapdoc.ResolutionInput)
	for _, i := range u.Inputs {
		m[i.Path] = i
	}
	return m
}

func inputChanges(a, b mapdoc.ResolutionUnit) []InputChange {
	left, right := inputIndex(a), inputIndex(b)
	changes := []InputChange{}
	for _, p := range unionKeys(left, right) {
		x, old := left[p]
		y, newer := right[p]
		status := "changed"
		switch {
		case !old:
			status = "added"
		case !newer:
			status = "removed"
		case x.Status != "complete" || y.Status != "complete":
			status = "unmappable"
		case x.SHA256 == y.SHA256 && slices.Equal(x.Roles, y.Roles):
			continue
		}
		changes = append(changes, InputChange{Path: p, Status: status, BaseRoles: x.Roles, HeadRoles: y.Roles})
	}
	return changes
}

func unassignedPaths(r *mapdoc.ResolutionReport) map[string]bool {
	paths := make(map[string]bool)
	if r != nil {
		for _, x := range r.Unassigned {
			paths[x.Path] = true
		}
	}
	return paths
}
func overlapsUnassigned(u mapdoc.ResolutionUnit, paths map[string]bool) bool {
	for _, p := range u.Members {
		if paths[p] {
			return true
		}
	}
	for _, in := range u.Inputs {
		if paths[in.Path] {
			return true
		}
	}
	return false
}

func compareUnits(a, b *mapdoc.ResolutionReport) *UnitComparison {
	if a == nil && b == nil {
		return nil
	}
	c := &UnitComparison{Units: []UnitChange{}, Unmappable: []mapdoc.ResolutionUnassigned{}}
	switch {
	case a == nil || b == nil:
		c.Reason = "missing_inventory"
	case a.Version != b.Version || a.RuleSet != b.RuleSet || a.Version != "1" || a.RuleSet != "maven-local-inputs-v1":
		c.Reason = "incompatible_rules"
	case !a.InventoryComplete || !b.InventoryComplete:
		c.Reason = "incomplete_inventory"
	}
	for _, r := range []*mapdoc.ResolutionReport{a, b} {
		if r != nil {
			c.Unmappable = append(c.Unmappable, r.Unassigned...)
		}
	}
	slices.SortFunc(c.Unmappable, func(a, b mapdoc.ResolutionUnassigned) int {
		if a.Path < b.Path || a.Path == b.Path && a.Reason < b.Reason {
			return -1
		}
		if a == b {
			return 0
		}
		return 1
	})
	c.Unmappable = slices.Compact(c.Unmappable)
	c.Uncertain = c.Reason != "" || len(c.Unmappable) > 0
	left, right := indexUnits(a), indexUnits(b)
	leftUnassigned, rightUnassigned := unassignedPaths(a), unassignedPaths(b)
	for _, id := range unionKeys(left, right) {
		old, had := left[id]
		next, has := right[id]
		change := UnitChange{ID: id, Inputs: []InputChange{}, Reason: c.Reason, Status: "unmappable"}
		switch {
		case c.Reason != "":
		case had && old.Fingerprint.RuleSet != mapdoc.ResolutionFingerprintRuleSet || has && next.Fingerprint.RuleSet != mapdoc.ResolutionFingerprintRuleSet:
			change.Reason = "incompatible_fingerprints"
		case !had || !has:
			present, other := old, rightUnassigned
			if !had {
				present, other = next, leftUnassigned
			}
			if present.Fingerprint.Status != "complete" {
				change.Reason = "incomplete_inputs"
			} else if overlapsUnassigned(present, other) {
				change.Reason = "unassigned_manifests"
			} else if !had {
				change.Status = "added"
			} else {
				change.Status = "removed"
			}
		case old.Fingerprint.Status != "complete" || next.Fingerprint.Status != "complete":
			change.Reason = "incomplete_inputs"
		default:
			change.Status = "unchanged"
			if old.Fingerprint.Digest != next.Fingerprint.Digest || !slices.Equal(old.Members, next.Members) {
				change.Status = "changed"
			}
		}
		if c.Reason == "" {
			change.Inputs = inputChanges(old, next)
			if change.Status == "unchanged" && len(change.Inputs) > 0 {
				change.Status = "changed"
			}
		}
		if change.Status == "unmappable" {
			c.Uncertain = true
		}
		c.Units = append(c.Units, change)
	}
	return c
}

func (r *Report) compareResolution(base, head mapdoc.Document) {
	r.ResolutionUnits = compareUnits(base.ResolutionUnits, head.ResolutionUnits)
	if r.ResolutionUnits == nil {
		return
	}
	if r.ResolutionUnits.Uncertain {
		r.Caveats = append(r.Caveats, "dependency inputs cannot be compared completely")
	}
	for _, unit := range r.ResolutionUnits.Units {
		switch unit.Status {
		case "added", "removed", "changed":
			r.add(Change{Entity: "resolution_unit", ID: unit.ID, Status: unit.Status, Fields: []string{"dependency_inputs"}, Material: true, Certainty: "observed"})
		case "unchanged":
			r.Counts.Unchanged++
		}
	}
}
