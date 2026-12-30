package reconcilerules

import (
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// The Maven adapter links parents only after confirming their coordinates.
// Module aggregation alone never makes a project's declarations inheritable.
type mavenInheritance struct {
	parents map[string]string
	unknown map[string]bool
}

func parentIndex(u *mapdoc.ResolutionUnit, remaining *int) (mavenInheritance, bool) {
	h := mavenInheritance{map[string]string{}, map[string]bool{}}
	for _, e := range u.Relationships {
		if !charge(remaining) {
			return h, false
		}
		if e.Kind == "parent" {
			if h.parents[e.From] != "" {
				h.unknown[e.From] = true
			}
			h.parents[e.From] = e.To
		}
	}
	for _, e := range u.ExternalReferences {
		if !charge(remaining) {
			return h, false
		}
		if e.Kind == "parent" {
			h.unknown[e.From] = true
		}
	}
	return h, true
}

type mavenScopes struct {
	managed map[string]string
	unknown bool
}

// Collect nearer declarations before more distant parents. Do not traverse
// arbitrary paths from declarations or consult the source of a saved snapshot.
func (x *Index) mavenRequirements(member string, h mavenInheritance, inputs map[string]mapdoc.ResolutionInput, remaining *int) ([]declarations.Requirement, mavenScopes, bool) {
	var reqs []declarations.Requirement
	scopes := mavenScopes{managed: map[string]string{}}
	seen, direct := map[string]bool{}, map[string]string{}
	for id := member; id != ""; id = h.parents[id] {
		if !charge(remaining) {
			return nil, scopes, false
		}
		p, ok := x.projects[id]
		if !ok || seen[id] || inputs[id].Status != "complete" || x.duplicates[id] || x.diagnostics[id] || h.unknown[id] {
			scopes.unknown = true
			if !ok || seen[id] {
				break
			}
		}
		seen[id] = true
		local := map[string]string{}
		for _, req := range p.Requirements {
			if !charge(remaining) {
				return nil, scopes, false
			}
			switch req.Kind {
			case "maven-parent":
				if h.parents[id] == "" {
					scopes.unknown = true
				}
			case "maven-dependency":
				key := mavenKey(req)
				if key != "" {
					if closer := direct[key]; closer != "" && closer != id {
						continue
					}
					direct[key] = id
				}
				reqs = append(reqs, req)
			case "maven-managed-dependency":
				key := mavenKey(req)
				if key == "" {
					continue
				}
				scope := "compile"
				if req.Maven != nil && req.Maven.Scope != nil {
					scope = *req.Maven.Scope
				}
				if _, duplicate := local[key]; duplicate || req.Condition != "" || req.State != "declared" || !mavenScope(scope) {
					scope = ""
				}
				local[key] = scope
			}
		}
		for key, scope := range local {
			if _, nearer := scopes.managed[key]; !nearer {
				scopes.managed[key] = scope
			}
		}
	}
	return reqs, scopes, true
}

// Only the unclassified JAR identity is comparable by the direct rules.
func mavenKey(req declarations.Requirement) string {
	if q := req.Maven; q != nil && (q.Type != nil && *q.Type != "jar" || q.Classifier != nil) {
		return ""
	}
	group, rest, ok := strings.Cut(req.Value, ":")
	artifact, _, _ := strings.Cut(rest, ":")
	if !ok || !atom(group) || !atom(artifact) {
		return ""
	}
	return group + ":" + artifact
}

func mavenScope(value string) bool {
	return slices.Contains([]string{"compile", "runtime", "test", "provided", "system"}, value)
}

func (s mavenScopes) apply(d *Direct, req declarations.Requirement) {
	if req.Maven != nil && req.Maven.Scope != nil || d.Key == "" {
		return
	}
	scope, managed := s.managed[d.Key]
	if s.unknown || managed && scope == "" {
		d.Scope = ""
		d.Reason = first(d.Reason, "maven_inherited_scope_unknown")
	} else if managed {
		d.Scope = scope
	}
}

func sharedBuildInput(name string) bool {
	base := path.Base(name)
	return strings.EqualFold(base, "Directory.Build.props") || strings.EqualFold(base, "Directory.Build.targets")
}
