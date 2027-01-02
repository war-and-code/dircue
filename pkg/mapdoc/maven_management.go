package mapdoc

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
)

// MavenManagementObservation records literal, local evidence, never an effective model.
type MavenManagementObservation struct {
	Version      string                       `json:"version"`
	Status       string                       `json:"status"`
	Declarations []MavenManagementDeclaration `json:"declarations"`
	Reasons      []string                     `json:"reasons"`
}
type MavenManagementDeclaration struct {
	Path       string                     `json:"path"`
	Group      string                     `json:"group"`
	Artifact   string                     `json:"artifact"`
	Type       string                     `json:"type"`
	Classifier string                     `json:"classifier,omitempty"`
	Version    string                     `json:"version,omitempty"`
	State      string                     `json:"state"`
	Condition  string                     `json:"condition,omitempty"`
	Candidates []MavenManagementCandidate `json:"candidates"`
	Reasons    []string                   `json:"reasons"`
}
type MavenManagementCandidate struct {
	Path      string                   `json:"path"`
	Version   string                   `json:"version,omitempty"`
	State     string                   `json:"state"`
	Condition string                   `json:"condition,omitempty"`
	Chain     []ResolutionRelationship `json:"chain"`
}

func normalizeMavenManagement(m *MavenManagementObservation) {
	if m == nil {
		return
	}
	slices.Sort(m.Reasons)
	m.Reasons = slices.Compact(m.Reasons)
	for i := range m.Declarations {
		d := &m.Declarations[i]
		slices.Sort(d.Reasons)
		d.Reasons = slices.Compact(d.Reasons)
		slices.SortFunc(d.Candidates, func(a, b MavenManagementCandidate) int {
			return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Version, b.Version), strings.Compare(a.State, b.State), strings.Compare(a.Condition, b.Condition), compareManagementChain(a.Chain, b.Chain))
		})
	}
	slices.SortFunc(m.Declarations, func(a, b MavenManagementDeclaration) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Group, b.Group), strings.Compare(a.Artifact, b.Artifact), strings.Compare(a.Type, b.Type), strings.Compare(a.Classifier, b.Classifier), strings.Compare(a.Version, b.Version), strings.Compare(a.Condition, b.Condition), strings.Compare(a.State, b.State), slices.Compare(a.Reasons, b.Reasons))
	})
}
func compareManagementChain(a, b []ResolutionRelationship) int {
	return slices.CompareFunc(a, b, func(x, y ResolutionRelationship) int {
		return cmp.Or(strings.Compare(x.From, y.From), strings.Compare(x.Kind, y.Kind), strings.Compare(x.To, y.To), strings.Compare(x.Evidence, y.Evidence))
	})
}
func validateMavenManagement(u ResolutionUnit, roles map[string][]string) error {
	m := u.MavenManagement
	if m == nil {
		return nil
	}
	if u.Ecosystem != "maven" || m.Version != "1" || (m.Status != "complete" && m.Status != "partial") || m.Declarations == nil || m.Reasons == nil || len(m.Declarations) > resolutionrules.MaxManagementDeclarations {
		return fmt.Errorf("invalid Maven management observation")
	}
	if m.Status == "complete" && (len(m.Reasons) != 0 || u.Coverage.LocalMembership != "complete" || u.Coverage.LocalInputs != "complete") {
		return fmt.Errorf("complete Maven observation has uncertainty")
	}
	for _, reason := range m.Reasons {
		if !slices.Contains([]string{"resolution_incomplete", "resolution_limit", "management_limit", "traversal_limit", "unresolved_management_identity"}, reason) {
			return fmt.Errorf("invalid Maven management reason")
		}
	}
	edges := map[ResolutionRelationship]bool{}
	for _, e := range u.Relationships {
		edges[e] = true
	}
	members := make(map[string]bool, len(u.Members))
	for _, p := range u.Members {
		members[p] = true
	}
	count := 0
	for _, d := range m.Declarations {
		if !members[d.Path] || !slices.Contains(roles[d.Path], "manifest") || d.Candidates == nil || d.Reasons == nil || !slices.Contains([]string{"declared", "conditional", "unresolved"}, d.State) {
			return fmt.Errorf("invalid Maven management declaration")
		}
		for _, reason := range d.Reasons {
			if !slices.Contains([]string{"explicit_version", "unresolved_or_conditional_declaration", "unresolved_or_conditional_candidate", "external_parent_or_bom", "multiple_candidates_or_override", "cycle_or_multiple_paths", "traversal_limit", "property_identity"}, reason) {
				return fmt.Errorf("invalid Maven declaration reason")
			}
			if m.Status == "complete" && reason != "explicit_version" && reason != "property_identity" {
				return fmt.Errorf("unqualified Maven observation")
			}
		}
		explicit := slices.Contains(d.Reasons, "explicit_version")
		uncertain := slices.Contains(d.Reasons, "unresolved_or_conditional_declaration")
		if (d.State != "declared" || d.Condition != "" || d.Group == "" || d.Artifact == "" || d.Type == "" || (explicit && d.Version == "") || d.Version == "[value-withheld]") && !uncertain {
			return fmt.Errorf("unqualified Maven declaration")
		}
		if (len(d.Candidates) > 1) != slices.Contains(d.Reasons, "multiple_candidates_or_override") {
			return fmt.Errorf("inconsistent Maven candidate count")
		}
		if d.Version != "" && !explicit || explicit && len(d.Candidates) != 0 {
			return fmt.Errorf("inconsistent explicit Maven version")
		}
		for _, c := range d.Candidates {
			count++
			if count > resolutionrules.MaxManagementCandidates {
				return fmt.Errorf("too many Maven management candidates")
			}
			if roles[c.Path] == nil || !slices.Contains([]string{"declared", "conditional", "unresolved"}, c.State) || c.Chain == nil || len(c.Chain) > 64 {
				return fmt.Errorf("invalid Maven management candidate")
			}
			if (c.State != "declared" || c.Condition != "" || resolutionrules.MavenCoordinatePart(c.Version, true) == "") && !slices.Contains(d.Reasons, "unresolved_or_conditional_candidate") {
				return fmt.Errorf("unqualified Maven candidate")
			}
			at := d.Path
			visited := map[string]bool{at: true}
			for _, e := range c.Chain {
				if e.From != at || e.Evidence != e.From || !slices.Contains(roles[e.To], e.Kind) || (e.Kind != "parent" && e.Kind != "bom-import") || !edges[e] {
					return fmt.Errorf("invalid Maven management chain")
				}
				if visited[e.To] {
					return fmt.Errorf("cyclic Maven management chain")
				}
				visited[e.To] = true
				at = e.To
			}
			if at != c.Path {
				return fmt.Errorf("invalid Maven management target")
			}
		}
	}
	return nil
}
