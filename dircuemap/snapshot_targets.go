package dircuemap

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/artifacts"
	"github.com/war-and-code/dircue/v2/internal/targets"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// TargetChanges distinguishes byte comparison from inspection and context
// evidence. Coverage remains the combined assessment, including omitted joins.
type TargetChanges struct {
	ComparisonCoverage
	IdentityCoverage   string         `json:"identity_coverage"`
	InspectionCoverage string         `json:"inspection_coverage"`
	Entries            []TargetChange `json:"entries"`
}
type TargetChange struct {
	ID              string  `json:"id"`
	Path            string  `json:"path"`
	ParentArchive   string  `json:"parent_archive,omitempty"`
	Status          string  `json:"status"`
	Reason          string  `json:"reason,omitempty"`
	MetadataStatus  string  `json:"metadata_status"`
	ContextCoverage string  `json:"context_coverage,omitempty"`
	Base            *Target `json:"base,omitempty"`
	Head            *Target `json:"head,omitempty"`
}
type UnassignedChanges struct {
	ComparisonCoverage
	Entries []UnassignedChange `json:"entries"`
}
type UnassignedChange struct {
	Path          string `json:"path"`
	BaseReason    string `json:"base_reason,omitempty"`
	HeadReason    string `json:"head_reason,omitempty"`
	Status        string `json:"status"`
	ObservedBytes string `json:"observed_bytes"`
	Reason        string `json:"reason,omitempty"`
}

func targetCount(s *savedSnapshot) int {
	if s.Targets == nil {
		return 0
	}
	return len(s.Targets.Entries)
}
func indexTargets(s *savedSnapshot) map[string]*Target {
	result := make(map[string]*Target, targetCount(s))
	if s.Targets == nil {
		return result
	}
	for i := range s.Targets.Entries {
		e := &s.Targets.Entries[i]
		slices.Sort(e.Roles)
		slices.SortFunc(e.Associations, targets.CompareAssociation)
		if m := e.Inspection.Metadata; m != nil {
			slices.Sort(m.Diagnostics)
			slices.SortFunc(m.Facts, func(a, b artifacts.Fact) int {
				return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.Name, b.Name), strings.Compare(a.Version, b.Version), strings.Compare(a.Source, b.Source))
			})
		}
		result[e.ID] = e
	}
	return result
}

// An opaque parent can establish its own byte identity but cannot prove a
// member absent. A missing top-level parent needs a complete enumeration.
func provesAbsence(e *Target, other *TargetInventory, index map[string]*Target) bool {
	if other == nil || other.Coverage.Enumeration != "complete" {
		return false
	}
	if e.ParentArchive == "" {
		return true
	}
	parent := index[e.ParentArchive]
	return parent == nil || parent.Membership == "complete"
}
func targetCoverage(a, b *savedSnapshot) TargetChanges {
	c := TargetChanges{
		ComparisonCoverage: selectionCoverage(a, b),
		IdentityCoverage:   "complete",
		InspectionCoverage: "complete",
		Entries:            []TargetChange{},
	}
	if a.Targets == nil || b.Targets == nil {
		c.unavailable("missing_target_inventory")
		return c
	}
	if a.Targets.Version != b.Targets.Version || a.Targets.Provider != b.Targets.Provider {
		c.incompatible("incompatible_target_rules")
		return c
	}
	if a.Targets.Limits != b.Targets.Limits {
		c.limit("target_limits_changed")
	}
	for _, t := range []*TargetInventory{a.Targets, b.Targets} {
		if t.Coverage.Enumeration != "complete" {
			c.limit("incomplete_enumeration")
			c.IdentityCoverage, c.InspectionCoverage = "partial", "partial"
		}
		if t.Coverage.Identity != "complete" {
			c.limit("incomplete_identity")
			// Embedded files have no standalone digest. Identical enclosing
			// bytes can still prove member equality in compareMember.
			if t.Coverage.Identity == "unavailable" || !slices.ContainsFunc(t.Entries, func(e Target) bool { return e.ParentArchive != "" }) {
				c.IdentityCoverage = "partial"
			}
		}
		if t.Coverage.Inspection != "complete" {
			c.limit("incomplete_inspection")
			c.InspectionCoverage = "partial"
		}
		for _, k := range slices.Sorted(maps.Keys(t.Omissions)) {
			c.limit(k)
		}
	}
	return c
}
func compareTargets(a, b *savedSnapshot, budget diffBudget) TargetChanges {
	out := targetCoverage(a, b)
	x, y := indexTargets(a), indexTargets(b)
	for _, id := range unionIDs(x, y) {
		l, r := x[id], y[id]
		e := l
		if e == nil {
			e = r
		}
		row := TargetChange{ID: id, Path: e.Path, ParentArchive: e.ParentArchive, Base: l, Head: r, Status: "unverified", MetadataStatus: "unverified"}
		if (l == nil || l.Inspection.Reason == "not_artifact_format") && (r == nil || r.Inspection.Reason == "not_artifact_format") {
			row.MetadataStatus = "not_applicable"
		}
		for _, side := range []*Target{l, r} {
			if side == nil {
				continue
			}
			if side.Kind == "container_definition" {
				row.ContextCoverage = "unknown"
				out.limit("container_context_unknown")
				out.InspectionCoverage = "partial"
			}
			if (side.Kind == "archive" || side.Kind == "oci_layout") && side.Membership != "complete" {
				out.limit("membership_unknown")
				out.InspectionCoverage = "partial"
			}
		}
		switch {
		case out.Compatibility != "comparable":
			row.Reason = out.Reasons[0]
		case l == nil:
			if provesAbsence(r, a.Targets, x) {
				row.Status = "added"
			} else {
				row.Reason = "base_absence_unverified"
			}
		case r == nil:
			if provesAbsence(l, b.Targets, y) {
				row.Status = "removed"
			} else {
				row.Reason = "head_absence_unverified"
			}
		default:
			if row.MetadataStatus != "not_applicable" {
				row.MetadataStatus = compareTargetMetadata(l.Inspection.Metadata, r.Inspection.Metadata)
			}
			switch {
			case e.ParentArchive != "":
				row.Status, row.Reason = compareMember(l, r, x[l.ParentArchive], y[r.ParentArchive])
			case l.Identity.Status != "complete" || r.Identity.Status != "complete":
				row.Reason = "whole_file_digest_unavailable"
			case l.Identity.SHA256 != r.Identity.SHA256 || l.Kind != r.Kind:
				row.Status = "changed"
			case l.Size != r.Size:
				row.Reason = "inconsistent_target_size"
			default:
				row.Status = "unchanged"
			}
		}
		if row.Status == "unverified" {
			out.limit("unverified_targets")
			out.IdentityCoverage = "partial"
		} else if (l == nil || r == nil) && e.Identity.Status != "complete" {
			out.IdentityCoverage = "partial"
		}
		out.Entries = append(out.Entries, row)
	}
	rank := func(v TargetChange) int {
		if v.MetadataStatus == "changed" {
			return 0
		}
		return priority(v.Status)
	}
	slices.SortFunc(out.Entries, func(x, y TargetChange) int {
		return cmp.Or(cmp.Compare(rank(x), rank(y)), strings.Compare(x.Path, y.Path), strings.Compare(x.ParentArchive, y.ParentArchive))
	})
	out.Entries = slices.DeleteFunc(out.Entries, func(v TargetChange) bool {
		if budget.take(v, 1) {
			return false
		}
		out.Omitted++
		out.limit("target_delta_limit_reached")
		out.IdentityCoverage, out.InspectionCoverage = "partial", "partial"
		return true
	})
	if out.Compatibility != "comparable" {
		out.IdentityCoverage, out.InspectionCoverage = "unavailable", "unavailable"
	}
	return out
}

// Matching member IDs bind the same path inside the same enclosing target.
// The ZIP index alone cannot prove equality when the enclosing bytes differ.
func compareMember(l, r, baseArchive, headArchive *Target) (string, string) {
	switch {
	case baseArchive == nil || headArchive == nil || baseArchive.Identity.Status != "complete" || headArchive.Identity.Status != "complete":
		return "unverified", "enclosing_archive_digest_unavailable"
	case baseArchive.Identity.SHA256 != headArchive.Identity.SHA256:
		return "unverified", "enclosing_archive_changed"
	case baseArchive.Size != headArchive.Size || l.Kind != r.Kind || l.Size != r.Size:
		return "unverified", "inconsistent_archive_member"
	default:
		return "unchanged", "enclosing_archive_unchanged"
	}
}

// Withheld fields cannot establish metadata parity. They do not erase a
// changed value for the same uniquely identified fact on both sides.
func compareTargetMetadata(a, b *artifacts.Observation) string {
	if a == nil || b == nil {
		return "unverified"
	}
	if a.Status == "complete" && b.Status == "complete" {
		if a.Format != b.Format || !slices.Equal(a.Facts, b.Facts) {
			return "changed"
		}
		return "unchanged"
	}
	usable := func(o *artifacts.Observation) bool {
		return o.Status == "complete" || o.Status == "partial" && len(o.Diagnostics) == 1 && o.Diagnostics[0] == "fields_withheld"
	}
	if !usable(a) || !usable(b) || a.Format != b.Format {
		return "unverified"
	}
	type key struct{ kind, name, source string }
	unique := func(o *artifacts.Observation) map[key]string {
		m := make(map[key]string, len(o.Facts))
		for _, f := range o.Facts {
			k := key{f.Kind, f.Name, f.Source}
			if _, seen := m[k]; seen {
				m[k] = ""
			} else {
				m[k] = f.Version
			}
		}
		return m
	}
	left, right := unique(a), unique(b)
	for k, v := range left {
		if v != "" && right[k] != "" && v != right[k] {
			return "changed"
		}
	}
	return "unverified"
}

func unassignedIndex(r *mapdoc.ResolutionReport) map[string]string {
	m := map[string]string{}
	if r != nil {
		for _, u := range r.Unassigned {
			m[u.Path] = u.Reason
		}
	}
	return m
}

func manifestDigests(s *savedSnapshot) map[string]string {
	hashes := map[string]string{}
	if s.ManifestFacts != nil {
		for _, f := range s.ManifestFacts.Files {
			if f.Status == "complete" {
				hashes[f.Path] = f.SHA256
			}
		}
	}
	if r := s.Map.ResolutionUnits; r != nil {
		for _, m := range r.Unassigned {
			if m.SHA256 != "" {
				hashes[m.Path] = m.SHA256
			}
		}
		for _, u := range r.Units {
			for _, in := range u.Inputs {
				if in.Status == "complete" {
					hashes[in.Path] = in.SHA256
				}
			}
		}
	}
	if s.Targets != nil {
		for _, e := range s.Targets.Entries {
			if e.ParentArchive != "" || e.Identity.Status != "complete" {
				continue
			}
			hashes[e.Path] = e.Identity.SHA256
		}
	}
	return hashes
}

func compareUnassigned(a, b *savedSnapshot, budget diffBudget) UnassignedChanges {
	out := UnassignedChanges{ComparisonCoverage: unitCoverage(a, b), Entries: []UnassignedChange{}}
	x, y := unassignedIndex(a.Map.ResolutionUnits), unassignedIndex(b.Map.ResolutionUnits)
	if len(x)+len(y) == 0 {
		return out
	}
	left, right := manifestDigests(a), manifestDigests(b)
	for _, p := range unionIDs(x, y) {
		row := UnassignedChange{Path: p, BaseReason: x[p], HeadReason: y[p], ObservedBytes: "unavailable", Status: "unverified"}
		if out.Compatibility == "comparable" && left[p] != "" && right[p] != "" {
			row.ObservedBytes = "equal"
			if left[p] != right[p] {
				row.ObservedBytes = "different"
			}
		}
		switch {
		case out.Compatibility != "comparable":
			row.Reason = out.Reasons[0]
		case x[p] == "":
			if a.Map.ResolutionUnits.InventoryComplete {
				row.Status = "added"
			} else {
				row.Reason = "base_absence_unverified"
			}
		case y[p] == "":
			if b.Map.ResolutionUnits.InventoryComplete {
				row.Status = "removed"
			} else {
				row.Reason = "head_absence_unverified"
			}
		default:
			switch {
			case row.ObservedBytes == "different" || x[p] != y[p]:
				row.Status = "changed"
			case row.ObservedBytes == "equal":
				row.Status = "unchanged"
			default:
				row.Reason = "whole_file_digest_unavailable"
			}
		}
		if row.Status == "unverified" {
			out.limit("unverified_manifest")
		}
		if x[p] != "" && y[p] != "" && row.ObservedBytes == "unavailable" {
			out.limit("incomplete_manifest_identity")
		}
		if len(p) > 2048 {
			out.Omitted++
			out.limit("unassigned_limit_reached")
			continue
		}
		out.Entries = append(out.Entries, row)
	}
	out.Entries = retainEvidence(out.Entries, func(v UnassignedChange) string { return v.Status }, budget, &out.ComparisonCoverage, "unassigned_limit_reached")
	return out
}
