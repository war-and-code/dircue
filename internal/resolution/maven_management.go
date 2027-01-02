package resolution

import (
	"cmp"
	"sort"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

type managementKey struct{ group, artifact, typ, classifier string }
type managementEntry struct {
	version string
	req     declarations.Requirement
}

func managementParts(r declarations.Requirement) (managementKey, string, bool) {
	parts := strings.Split(r.Value, ":")
	if len(parts) < 2 || len(parts) > 3 || len(parts) == 3 && r.MavenGroupUncertain && !r.MavenVersionPresent {
		return managementKey{}, "", false
	}
	k := managementKey{group: parts[0], artifact: parts[1], typ: "jar"}
	version := ""
	if len(parts) == 3 {
		version = r.MavenLiteralVersion
		if version == "" {
			version = parts[2]
		}
	}
	if r.Maven != nil {
		if r.Maven.Type != nil {
			k.typ = *r.Maven.Type
		}
		if r.Maven.Classifier != nil {
			k.classifier = *r.Maven.Classifier
		}
	}
	valid := !r.MavenGroupUncertain &&
		resolutionrules.MavenCoordinatePart(k.group, false) != "" &&
		resolutionrules.MavenCoordinatePart(k.artifact, false) != "" &&
		resolutionrules.MavenCoordinatePart(k.typ, false) != "" &&
		(k.classifier == "" || resolutionrules.MavenCoordinatePart(k.classifier, false) != "")
	return k, version, valid
}

// addMavenManagement uses only already-qualified local relationships. Every
// traversal and retained candidate consumes the shared work and text budgets.
func addMavenManagement(u *Unit, ps map[string]declarations.Project, managed map[string]map[managementKey][]managementEntry, remaining, textBudget *int) {
	m := &mapdoc.MavenManagementObservation{Version: "1", Status: "complete", Declarations: []mapdoc.MavenManagementDeclaration{}, Reasons: []string{}}
	u.MavenManagement = m
	if u.Coverage.LocalInputs != "complete" || u.Coverage.LocalMembership != "complete" {
		m.Status = "partial"
		m.Reasons = append(m.Reasons, "resolution_incomplete")
	}
	external := map[string]bool{}
	for _, ref := range u.ExternalReferences {
		if ref.Kind == "parent" || ref.Kind == "bom-import" {
			external[ref.From] = true
		}
	}
	edges := map[string][]Relationship{}
	for _, e := range u.Relationships {
		if e.Kind == "parent" || e.Kind == "bom-import" {
			edges[e.From] = append(edges[e.From], e)
		}
	}
	for p := range edges {
		sort.Slice(edges[p], func(i, j int) bool {
			a, b := edges[p][i], edges[p][j]
			if a.Kind != b.Kind {
				return a.Kind < b.Kind
			}
			return a.To < b.To
		})
	}
	candidateCount := 0
	for _, member := range u.Members {
		for _, r := range ps[member].Requirements {
			if r.Kind != "maven-dependency" {
				continue
			}
			k, v, ok := managementParts(r)
			d := mapdoc.MavenManagementDeclaration{Path: member, Group: k.group, Artifact: k.artifact, Type: k.typ, Classifier: k.classifier, Version: v, State: r.State, Condition: r.Condition, Candidates: []mapdoc.MavenManagementCandidate{}, Reasons: []string{}}
			*remaining--
			*textBudget -= len(member) + len(k.group) + len(k.artifact) + len(v) + len(r.Condition) + len(k.typ) + len(k.classifier)
			if *remaining < 0 || *textBudget < 0 || len(m.Declarations) >= resolutionrules.MaxManagementDeclarations {
				m.Status = "partial"
				m.Reasons = append(m.Reasons, "management_limit")
				return
			}
			if !ok || r.State != "declared" || r.Condition != "" {
				d.Reasons = append(d.Reasons, "unresolved_or_conditional_declaration")
			}
			if r.MavenIdentityProperty {
				d.Reasons = append(d.Reasons, "property_identity")
			}
			if v != "" || r.MavenVersionPresent {
				if v == "" || v == "[value-withheld]" {
					d.Reasons = append(d.Reasons, "unresolved_or_conditional_declaration")
				}
				d.Reasons = append(d.Reasons, "explicit_version")
			} else if ok {
				type step struct {
					path  string
					chain []Relationship
				}
				queue := []step{{member, []Relationship{}}}
				visited := map[string]bool{member: true}
				for len(queue) > 0 {
					s := queue[0]
					queue = queue[1:]
					*remaining--
					if *remaining < 0 {
						m.Status = "partial"
						m.Reasons = append(m.Reasons, "management_limit")
						return
					}
					if external[s.path] {
						d.Reasons = append(d.Reasons, "external_parent_or_bom")
					}
					if len(managed[s.path][managementKey{}]) > 0 {
						m.Status = "partial"
						m.Reasons = append(m.Reasons, "unresolved_management_identity")
					}
					for _, x := range managed[s.path][k] {
						candidateCount++
						c := mapdoc.MavenManagementCandidate{Path: s.path, Version: x.version, State: x.req.State, Condition: x.req.Condition, Chain: append([]Relationship{}, s.chain...)}
						*remaining--
						*textBudget -= len(c.Path) + len(c.Version) + len(c.Condition) + managementChainCost(c.Chain)
						if *remaining < 0 || *textBudget < 0 || candidateCount > resolutionrules.MaxManagementCandidates {
							m.Status = "partial"
							m.Reasons = append(m.Reasons, "management_limit")
							return
						}
						d.Candidates = append(d.Candidates, c)
						if x.req.State != "declared" || x.req.Condition != "" || x.req.PotentialBOM || resolutionrules.MavenCoordinatePart(x.version, true) == "" {
							d.Reasons = append(d.Reasons, "unresolved_or_conditional_candidate")
						}
					}
					for _, e := range edges[s.path] {
						*remaining--
						if *remaining < 0 {
							m.Status = "partial"
							m.Reasons = append(m.Reasons, "management_limit")
							return
						}
						if len(s.chain) >= 64 {
							d.Reasons = append(d.Reasons, "traversal_limit")
							m.Status = "partial"
							m.Reasons = append(m.Reasons, "traversal_limit")
							continue
						}
						if visited[e.To] {
							d.Reasons = append(d.Reasons, "cycle_or_multiple_paths")
							continue
						}
						visited[e.To] = true
						chain := append(append([]Relationship{}, s.chain...), e)
						queue = append(queue, step{e.To, chain})
					}
				}
				if len(d.Candidates) > 1 {
					d.Reasons = append(d.Reasons, "multiple_candidates_or_override")
				}
			}
			d.Reasons = unique(d.Reasons)
			for _, reason := range d.Reasons {
				if reason != "explicit_version" {
					m.Status = "partial"
				}
			}
			m.Declarations = append(m.Declarations, d)
		}
	}
	sort.Slice(m.Declarations, func(i, j int) bool {
		a, b := m.Declarations[i], m.Declarations[j]
		return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Group, b.Group), strings.Compare(a.Artifact, b.Artifact), strings.Compare(a.Type, b.Type), strings.Compare(a.Classifier, b.Classifier), strings.Compare(a.Version, b.Version), strings.Compare(a.Condition, b.Condition), strings.Compare(a.State, b.State)) < 0
	})
	m.Reasons = unique(m.Reasons)
}

func managementChainCost(chain []Relationship) int {
	n := 0
	for _, e := range chain {
		n += len(e.From) + len(e.To) + len(e.Kind) + len(e.Evidence)
	}
	return n
}
func indexMavenManagement(ps map[string]declarations.Project) (map[string]map[managementKey][]managementEntry, int) {
	count := 0
	out := map[string]map[managementKey][]managementEntry{}
	for p, project := range ps {
		for _, r := range project.Requirements {
			if r.Kind != "maven-managed-dependency" {
				continue
			}
			count++
			k, v, ok := managementParts(r)
			if !ok {
				k = managementKey{}
			}
			if out[p] == nil {
				out[p] = map[managementKey][]managementEntry{}
			}
			out[p][k] = append(out[p][k], managementEntry{v, r})
		}
	}
	return out, count
}
