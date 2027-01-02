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
	parents     map[string]string
	imports     map[string][]string
	unknown     map[string]bool
	externalBOM map[string]bool
}

func inheritanceIndex(u *mapdoc.ResolutionUnit, remaining *int) (mavenInheritance, bool) {
	h := mavenInheritance{parents: map[string]string{}, imports: map[string][]string{}, unknown: map[string]bool{}, externalBOM: map[string]bool{}}
	for _, e := range u.Relationships {
		if !charge(remaining) {
			return h, false
		}
		switch e.Kind {
		case "bom-import":
			h.imports[e.From] = append(h.imports[e.From], e.To)
		case "parent":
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
		if e.Kind == "bom-import" {
			h.externalBOM[e.From] = true
		} else if e.Kind == "parent" {
			h.unknown[e.From] = true
		}
	}
	return h, true
}

type mavenScopes struct {
	managed, imported map[string]string
	shadowed          map[string]bool
	unknown           bool
	externalBOM       bool
}

// Collect nearer declarations before more distant parents. Do not traverse
// arbitrary paths from declarations or consult the source of a saved snapshot.
func (x *Index) mavenRequirements(member string, h mavenInheritance, inputs map[string]mapdoc.ResolutionInput, remaining *int) ([]declarations.Requirement, mavenScopes, bool) {
	var reqs []declarations.Requirement
	scopes := mavenScopes{managed: map[string]string{}, imported: map[string]string{}, shadowed: map[string]bool{}}
	queue := []string{member}
	seen, direct := map[string]bool{}, map[string]string{}
	// Visit the inheritance chain first. Imports and their ancestors
	// supply managed scopes only, never direct dependencies.
	for i := 0; i < len(queue); i++ {
		inheritance := i == 0
		for id := queue[i]; id != ""; id = h.parents[id] {
			if !charge(remaining) {
				return nil, scopes, false
			}
			if seen[id] {
				// Several BOMs can share their parent with the importer.
				if inheritance {
					scopes.unknown = true
				}
				break
			}
			p, ok := x.projects[id]
			if !ok {
				scopes.unknown = true
				break
			}
			if inputs[id].Status != "complete" || x.duplicates[id] || x.diagnostics[id] || h.unknown[id] {
				scopes.unknown = true
			}
			scopes.externalBOM = scopes.externalBOM || h.externalBOM[id]
			seen[id] = true
			for _, target := range h.imports[id] {
				if !charge(remaining) {
					return nil, scopes, false
				}
				queue = append(queue, target)
			}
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
				case "maven-bom-import":
					if len(h.imports[id]) == 0 {
						scopes.externalBOM = true
					}
				case "maven-dependency":
					if !inheritance {
						continue
					}
					key := mavenKey(req)
					if key != "" {
						if closer := direct[key]; closer != "" && closer != id {
							if req.Maven != nil && req.Maven.Scope != nil {
								scopes.shadowed[key] = true
							}
							continue
						}
						direct[key] = id
					}
					req.Evidence = id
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
				if !inheritance {
					// Saved edges have no import order. Only agreement
					// among all imported candidates can establish scope.
					if previous, ok := scopes.imported[key]; ok && previous != scope {
						scope = ""
					}
					scopes.imported[key] = scope
				} else if _, nearer := scopes.managed[key]; !nearer {
					scopes.managed[key] = scope
				}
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
	if !managed && !s.externalBOM {
		scope, managed = s.imported[d.Key]
	}
	if s.unknown || s.shadowed[d.Key] || !managed && s.externalBOM || managed && scope == "" {
		// The package can still be observed. Only its absence depends on scope.
		d.Scope = ""
		d.AbsenceReason = "maven_inherited_scope_unknown"
	} else if managed {
		d.Scope = scope
	}
}

func sharedBuildInput(name string) bool {
	base := path.Base(name)
	return strings.EqualFold(base, "Directory.Build.props") || strings.EqualFold(base, "Directory.Build.targets")
}
