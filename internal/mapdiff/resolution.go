package mapdiff

import (
	"cmp"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// UnitComparison concerns observed local inputs. It makes no assertion about
// the freshness of external artifacts or an effective dependency graph.
type UnitComparison struct {
	Solutions  []SolutionChange  `json:"solution_groups,omitempty"`
	Units      []UnitChange      `json:"units"`
	Unmappable []UnassignedInput `json:"unmappable"`
	Uncertain  bool              `json:"uncertain"`
	Reason     string            `json:"reason,omitempty"`
}

// UnassignedInput is a path/reason pair across both maps. Only snapshot
// comparison distinguishes the two sides and compares their observed bytes.
type UnassignedInput struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// SolutionChange compares declared solution associations, independently of restore units.
type SolutionChange struct {
	fields        []string
	Path          string `json:"path"`
	Status        string `json:"status"`
	Reason        string `json:"reason,omitempty"`
	ObservedBytes string `json:"observed_bytes,omitempty"`
}

type UnitChange struct {
	ID     string        `json:"id"`
	Status string        `json:"status"`
	Inputs []InputChange `json:"inputs"`
	Reason string        `json:"reason,omitempty"`
}
type InputChange struct {
	ObservedBytes string   `json:"observed_bytes,omitempty"`
	Path          string   `json:"path"`
	Status        string   `json:"status"`
	BaseRoles     []string `json:"base_roles,omitempty"`
	HeadRoles     []string `json:"head_roles,omitempty"`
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

func roleLabel(roles []string) string {
	if len(roles) == 0 {
		return "none"
	}
	return strings.Join(roles, ", ")
}

func (c InputChange) ByteLabel() string {
	if c.ObservedBytes == "" {
		return ""
	}
	return ", observed bytes " + c.ObservedBytes
}

func (c InputChange) BaseLabel() string { return roleLabel(c.BaseRoles) }
func (c InputChange) HeadLabel() string { return roleLabel(c.HeadRoles) }

// Both input lists are already sorted and unique after map normalization.
func inputChanges(a, b mapdoc.ResolutionUnit, uncertain, compatible bool) []InputChange {
	left, right := a.Inputs, b.Inputs
	changes := []InputChange{}
	for len(left) > 0 || len(right) > 0 {
		var change InputChange
		switch {
		case len(right) == 0 || len(left) > 0 && left[0].Path < right[0].Path:
			change = InputChange{Path: left[0].Path, Status: "removed", BaseRoles: left[0].Roles}
			left = left[1:]
		case len(left) == 0 || right[0].Path < left[0].Path:
			change = InputChange{Path: right[0].Path, Status: "added", HeadRoles: right[0].Roles}
			right = right[1:]
		default:
			x, y := left[0], right[0]
			left, right = left[1:], right[1:]
			if !uncertain && x.SHA256 == y.SHA256 && slices.Equal(x.Roles, y.Roles) {
				continue
			}
			change = InputChange{Path: x.Path, Status: "changed", BaseRoles: x.Roles, HeadRoles: y.Roles}
			if compatible && x.Status == "complete" && y.Status == "complete" && x.SHA256 != "" && y.SHA256 != "" {
				change.ObservedBytes = "different"
				if x.SHA256 == y.SHA256 {
					change.ObservedBytes = "equal"
				}
			}
		}
		if uncertain {
			change.Status = "unmappable"
			if change.ObservedBytes == "" {
				change.ObservedBytes = "unavailable"
			}
		}
		changes = append(changes, change)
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

// CompareUnits compares canonical resolution inventories in normalized maps.
// Either inventory may be absent. No source paths are opened.
func CompareUnits(a, b *mapdoc.ResolutionReport) *UnitComparison {
	if a == nil && b == nil {
		return nil
	}
	c := &UnitComparison{Units: []UnitChange{}, Unmappable: []UnassignedInput{}}
	switch {
	case a == nil || b == nil:
		c.Reason = "missing_inventory"
	case a.Version != b.Version || a.RuleSet != b.RuleSet || a.Version != resolutionrules.Version || a.RuleSet != resolutionrules.Legacy && a.RuleSet != resolutionrules.Previous && a.RuleSet != resolutionrules.Current:
		c.Reason = "incompatible_rules"
	case !a.InventoryComplete || !b.InventoryComplete:
		c.Reason = "incomplete_inventory"
	}
	for _, r := range []*mapdoc.ResolutionReport{a, b} {
		if r != nil {
			for _, input := range r.Unassigned {
				c.Unmappable = append(c.Unmappable, UnassignedInput{Path: input.Path, Reason: input.Reason})
			}
		}
	}
	slices.SortFunc(c.Unmappable, func(a, b UnassignedInput) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Reason, b.Reason))
	})
	c.Unmappable = slices.Compact(c.Unmappable)
	c.Uncertain = c.Reason != "" || len(c.Unmappable) > 0
	left, right := indexUnits(a), indexUnits(b)
	leftUnassigned, rightUnassigned := unassignedPaths(a), unassignedPaths(b)
	for _, id := range unionKeys(left, right) {
		old, had := left[id]
		next, has := right[id]
		supported := (!had || resolutionrules.Supported(a.Version, a.RuleSet, old.Ecosystem, old.AdapterVersion)) &&
			(!has || resolutionrules.Supported(b.Version, b.RuleSet, next.Ecosystem, next.AdapterVersion))
		// Another adapter version can select other inputs for the same files.
		sameAdapter := !had || !has || old.AdapterVersion == next.AdapterVersion
		fingerprints := (!had || old.Fingerprint.RuleSet == mapdoc.ResolutionFingerprintRuleSet) &&
			(!has || next.Fingerprint.RuleSet == mapdoc.ResolutionFingerprintRuleSet)
		change := UnitChange{ID: id, Inputs: []InputChange{}, Status: "unmappable"}
		switch {
		case c.Reason != "" && (c.Reason != "incomplete_inventory" || (a.RuleSet != resolutionrules.Current && a.RuleSet != resolutionrules.Previous) || !had || !has):
			change.Reason = c.Reason
		case !supported || !sameAdapter:
			change.Reason = "incompatible_rules"
		case !fingerprints:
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
		// Compare bytes only within the same unit under compatible rules.
		// A one-sided path or a moved owner never supplies a second digest.
		// An incomplete legacy inventory still has comparable observations for
		// shared paths. It retains its original unit-level reason and status.
		compatible := had && has && a.RuleSet == b.RuleSet && supported && sameAdapter && fingerprints
		change.Inputs = inputChanges(old, next, change.Status == "unmappable", compatible)
		if change.Status == "unchanged" && len(change.Inputs) > 0 {
			change.Status = "changed"
		}
		if change.Status == "unmappable" {
			c.Uncertain = true
		}
		c.Units = append(c.Units, change)
	}
	c.Solutions = compareSolutions(a, b, c.Reason)
	for _, change := range c.Solutions {
		if change.Status == "unmappable" {
			c.Uncertain = true
		}
	}
	return c
}

// Solution groups were introduced with the current multi-ecosystem rules.
// Older inventories cannot establish that a group is absent.
func compareSolutions(a, b *mapdoc.ResolutionReport, reason string) []SolutionChange {
	left, right := map[string]mapdoc.SolutionGroup{}, map[string]mapdoc.SolutionGroup{}
	if a != nil {
		for _, g := range a.SolutionGroups {
			left[g.Path] = g
		}
	}
	if b != nil {
		for _, g := range b.SolutionGroups {
			right[g.Path] = g
		}
	}
	var changes []SolutionChange
	compatible := a != nil && b != nil && a.Version == resolutionrules.Version && b.Version == resolutionrules.Version && a.RuleSet == resolutionrules.Current && b.RuleSet == resolutionrules.Current
	for _, path := range unionKeys(left, right) {
		old, had := left[path]
		next, has := right[path]
		change := SolutionChange{Path: path, Status: "unmappable"}
		if compatible && had && has && old.Version == "1" && next.Version == "1" && old.SHA256 != "" && next.SHA256 != "" {
			change.ObservedBytes = "different"
			if old.SHA256 == next.SHA256 {
				change.ObservedBytes = "equal"
			}
		}
		switch {
		case reason != "":
			change.Reason = reason
		case !compatible:
			change.Reason = "incompatible_rules"
		case had && old.Version != "1" || has && next.Version != "1":
			change.Reason = "incompatible_rules"
		case had && old.Status != "complete" || has && next.Status != "complete":
			change.Reason = "incomplete_solution_group"
		case !had:
			change.Status = "added"
		case !has:
			change.Status = "removed"
		default:
			change.Status = "unchanged"
			if old.SHA256 != next.SHA256 {
				change.fields = append(change.fields, "solution_manifest")
			}
			if old.Base != next.Base || !slices.Equal(old.Members, next.Members) {
				change.fields = append(change.fields, "solution_membership")
			}
			if len(change.fields) != 0 {
				change.Status = "changed"
			}
		}
		changes = append(changes, change)
	}
	return changes
}

func (r *Report) compareResolution(base, head mapdoc.Document) {
	r.ResolutionUnits = CompareUnits(base.ResolutionUnits, head.ResolutionUnits)
	if r.ResolutionUnits == nil {
		return
	}
	if r.ResolutionUnits.Uncertain {
		r.Caveats = append(r.Caveats, "dependency inputs cannot be compared completely")
	}
	for _, solution := range r.ResolutionUnits.Solutions {
		switch solution.Status {
		case "added", "removed", "changed":
			fields := solution.fields
			if solution.Status != "changed" {
				fields = []string{"solution_group"}
			}
			r.add(Change{Entity: "solution_group", ID: solution.Path, Status: solution.Status, Fields: fields, Material: true, Certainty: "observed"})
		case "unchanged":
			r.Counts.Unchanged++
		}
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
