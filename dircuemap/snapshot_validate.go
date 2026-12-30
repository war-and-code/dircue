package dircuemap

import (
	"regexp"

	"github.com/war-and-code/dircue/v2/internal/targets"
)

// These identifiers are producer-defined rule names and codes, never source
// expressions. Unknown versions can still be described as incompatible.
var observationCode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.+-]{0,127}$`)

// consistentEvidence checks joins which cannot be expressed by the individual
// schemas. Never choose between contradictory complete reads of the same path.
func (s *SnapshotReport) consistentEvidence() bool {
	if s.Selection != nil && (s.Selection.TreeSize != s.Profile.Discovery.Scope.MaxTreeSize ||
		s.Content != nil && s.Content.TreeSize != s.Selection.TreeSize) {
		return false
	}
	d := s.Profile.Declarations
	seen := make(map[string]bool, len(d.Projects))
	retained := 0
	for _, p := range d.Projects {
		if seen[p.ID] {
			return false
		}
		seen[p.ID] = true
		retained += len(p.Requirements) + len(p.References) + len(p.Interfaces)
	}
	if retained != d.Coverage.RetainedObservations || d.Status == "skipped" && len(d.Projects) > 0 ||
		d.Status == "complete" && (d.Coverage.OmittedFiles != 0 || d.Coverage.OmittedDiagnostics != 0 || len(d.Diagnostics) != 0) {
		return false
	}
	digests := map[string]string{}
	if r := s.Map.ResolutionUnits; r != nil {
		if !observationCode.MatchString(r.Version) || !observationCode.MatchString(r.RuleSet) {
			return false
		}
		for _, u := range r.Units {
			if !observationCode.MatchString(u.Ecosystem) || u.AdapterVersion != "" && !observationCode.MatchString(u.AdapterVersion) || !observationCode.MatchString(u.Fingerprint.RuleSet) {
				return false
			}
			for _, in := range u.Inputs {
				for _, role := range in.Roles {
					if !observationCode.MatchString(role) {
						return false
					}
				}
				if in.Status == "complete" {
					if h := digests[in.Path]; h != "" && h != in.SHA256 {
						return false
					}
					digests[in.Path] = in.SHA256
				}
			}
		}
		for _, m := range r.Unassigned {
			if !observationCode.MatchString(m.Reason) {
				return false
			}
			if m.SHA256 != "" {
				digests[m.Path] = m.SHA256
			}
		}
	}
	if s.ManifestFacts != nil {
		for _, f := range s.ManifestFacts.Files {
			if f.Status != "complete" {
				continue
			}
			if h := digests[f.Path]; h != "" && h != f.SHA256 {
				return false
			}
			digests[f.Path] = f.SHA256
		}
	}
	if t := s.Targets; t != nil {
		// The original inventory did not include every manifest.
		requireTargets := t.Version != "1.0.0" && t.Coverage.Enumeration == "complete"
		// Every declaration project and unassigned manifest came from a
		// selected path, even when its digest could not be retained.
		if requireTargets && s.Map.ResolutionUnits != nil {
			for _, m := range s.Map.ResolutionUnits.Unassigned {
				seen[m.Path] = true
			}
		}
		for _, e := range t.Entries {
			if e.ParentArchive != "" {
				continue
			}
			delete(seen, e.Path)
			if h := digests[e.Path]; h != "" {
				m := e.Inspection.Metadata
				if e.Identity.Status == "complete" && e.Identity.SHA256 != h || m != nil && m.ReadScope == "complete" && m.SHA256 != h {
					return false
				}
				delete(digests, e.Path)
			}
		}
		if requireTargets {
			if len(seen) > 0 {
				return false
			}
			for p := range digests {
				if targets.Kind(p, false) != "" {
					return false
				}
			}
		}
	}
	return true
}
