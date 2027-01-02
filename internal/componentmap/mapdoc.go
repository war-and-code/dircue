package componentmap

import (
	"path/filepath"
	"strings"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

var componentRule = &mapdoc.Producer{ID: "dircue/component-declarations", Version: "1.0.0"}
var gradleWorkspaceRule = &mapdoc.Producer{ID: "dircue/gradle-workspace", Version: "1.0.0"}

// MapFacts converts a fragment into map document nodes and edges. Qualified
// references become attributable facts on their source component.
func MapFacts(fragment Fragment) ([]mapdoc.Node, []mapdoc.Edge) {
	nodes := make([]mapdoc.Node, 0, len(fragment.Components))
	edges := make([]mapdoc.Edge, 0, len(fragment.Relationships))
	ids := make(map[string]string, len(fragment.Components))
	indices := make(map[string]int, len(fragment.Components))
	for _, c := range fragment.Components {
		paths := []string{c.Manifest}
		if c.Root != "." && c.Root != c.Manifest {
			paths = append(paths, c.Root)
		}
		n := mapdoc.NewNode(mapdoc.NodeComponent, paths, c.Kind)
		n.Name = c.Name
		n.Coverage = mapCoverage(c.Coverage, "declaration input was incomplete")
		rule := componentRule
		if c.gradleSettingsRoot {
			rule = gradleWorkspaceRule
		}
		n.Evidence = []mapdoc.Evidence{evidenceWithRule(mapdoc.BasisDeclaredConfig, c.Manifest, rule)}
		n.Properties = map[string]string{"root": c.Root, "ecosystem": c.Ecosystem, "project_kind": c.Kind}
		if language := primaryProjectLanguage(c.Manifest); language != "" {
			n.Properties["language"] = language
			n.Properties["language_basis"] = "project_file_extension"
			n.Properties["language_scope"] = "declared_primary_project_language"
		}
		for _, requirement := range c.Requirements {
			coverage := mapdoc.Coverage{Status: mapdoc.CoverageComplete}
			if requirement.State == "conditional" || requirement.State == "unresolved" {
				coverage = mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: []string{"declaration_" + requirement.State}}
			}
			properties := map[string]string{"ecosystem": c.Ecosystem}
			if requirement.Maven != nil {
				for key, value := range map[string]*string{"maven_scope": requirement.Maven.Scope, "maven_optional": requirement.Maven.Optional, "maven_type": requirement.Maven.Type, "maven_classifier": requirement.Maven.Classifier} {
					if value != nil {
						properties[key] = *value
					}
				}
			}
			n.Facts = append(n.Facts, mapdoc.Fact{Kind: "declared_requirement", Name: requirement.Kind, Value: requirement.Value, State: requirement.State, Condition: requirement.Condition, Properties: properties, Coverage: coverage, Evidence: []mapdoc.Evidence{evidence(mapdoc.BasisDeclaredConfig, requirement.Evidence)}})
		}
		if c.Version != "" {
			n.Properties["version"] = c.Version
		}
		ids[c.Key] = n.ID
		indices[c.Key] = len(nodes)
		nodes = append(nodes, n)
	}
	for _, q := range fragment.QualifiedReferences {
		i, ok := indices[q.From]
		if !ok {
			continue
		}
		properties := map[string]string{"declaration_kind": q.DeclarationKind, "reason": q.Reason}
		if q.Target != "" {
			properties["target"] = q.Target
		}
		if q.TargetStatus != "" {
			properties["target_status"] = q.TargetStatus
		}
		rule := componentRule
		if q.gradleSettingsEvidence {
			rule = gradleWorkspaceRule
		}
		nodes[i].Facts = append(nodes[i].Facts, mapdoc.Fact{Kind: "qualified_local_reference", Value: q.Value, State: q.State, Condition: q.Condition, Properties: properties, Coverage: mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: []string{q.Reason}}, Evidence: []mapdoc.Evidence{evidenceWithRule(mapdoc.BasisDeclaredConfig, q.Evidence, rule)}})
	}
	for _, r := range fragment.Relationships {
		from, fromOK := ids[r.From]
		to, toOK := ids[r.To]
		if !fromOK || !toOK {
			continue
		}
		kind := mapdoc.EdgeType(r.Type)
		discriminator := strings.Join([]string{r.DeclarationKind, r.Evidence, r.State, r.Condition}, "\x00")
		e := mapdoc.NewEdge(kind, from, to, discriminator)
		e.Coverage = mapCoverage(r.Coverage, "relationship requires build evaluation")
		basis := mapdoc.BasisResolvedReference
		if r.DeclarationKind == "root-containment" {
			basis = mapdoc.BasisRuleInferred
		}
		rule := componentRule
		if r.gradleSettingsEvidence {
			rule = gradleWorkspaceRule
		}
		e.Evidence = []mapdoc.Evidence{evidenceWithRule(basis, r.Evidence, rule)}
		if r.gradleSettingsEvidence {
			// The settings file declares membership; the selected member's
			// manifest establishes the component to which that declaration joins.
			member := nodes[indices[r.From]]
			if len(member.Evidence) > 0 && member.Evidence[0].Path != r.Evidence {
				e.Evidence = append(e.Evidence, member.Evidence[0])
			}
		}
		e.Properties = map[string]string{"declaration_kind": r.DeclarationKind, "state": r.State}
		if r.Condition != "" {
			e.Properties["condition"] = r.Condition
		}
		edges = append(edges, e)
	}
	return nodes, edges
}

func primaryProjectLanguage(manifest string) string {
	switch strings.ToLower(filepath.Ext(manifest)) {
	case ".csproj":
		return "C#"
	case ".vbproj":
		return "Visual Basic .NET"
	case ".fsproj":
		return "F#"
	default:
		return ""
	}
}

func evidence(basis mapdoc.EvidenceBasis, filename string) mapdoc.Evidence {
	return evidenceWithRule(basis, filename, componentRule)
}

func evidenceWithRule(basis mapdoc.EvidenceBasis, filename string, rule *mapdoc.Producer) mapdoc.Evidence {
	return mapdoc.Evidence{Basis: basis, Path: filename, SourceKind: mapdoc.SourceConfiguration, Rule: rule}
}

func mapCoverage(status, reason string) mapdoc.Coverage {
	if status == "complete" {
		return mapdoc.Coverage{Status: mapdoc.CoverageComplete, Reasons: []string{}}
	}
	if status == "partial" {
		return mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: []string{reason}}
	}
	return mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: []string{reason}}
}
