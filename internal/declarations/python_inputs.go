package declarations

import (
	"slices"
	"strings"
)

// PythonInputSelection exposes only the uv membership and local source facts
// needed to select files. It uses the same bounded parse as the declarations.
type PythonInputSelection struct {
	Workspace, MembershipPartial                          bool
	Patterns                                              []string
	SourcePaths                                           []string
	ConditionalSource, WorkspaceSource                    bool
	Overrides, Sources, Constraints, ExcludesDependencies bool
}

func PythonInputs(d *Document) PythonInputSelection {
	data, ok := d.Data.(*pythonData)
	if !ok {
		return PythonInputSelection{}
	}
	if !data.managed {
		return PythonInputSelection{MembershipPartial: data.workspace || len(data.sources) > 0}
	}
	s := PythonInputSelection{
		Workspace: data.workspace, MembershipPartial: data.invalidMembers || data.invalidPatterns || d.limited,
		Overrides: data.overrides, Sources: len(data.sources) != 0,
		Constraints: data.constraints, ExcludesDependencies: data.excludesDependencies,
	}
	for _, diag := range d.Diagnostics {
		if diag.Code == "invalid-python-table" {
			s.MembershipPartial = true
		}
	}
	s.Patterns = slices.Clone(data.patterns)
	for _, exclude := range data.excludes {
		s.Patterns = append(s.Patterns, "!"+exclude)
	}
	for _, sources := range data.sources {
		for _, source := range sources {
			if source.marker != "" {
				s.ConditionalSource = true
			}
			if source.kind == "workspace" {
				s.WorkspaceSource = true
			}
			if source.target != "" && !source.invalid {
				s.SourcePaths = append(s.SourcePaths, source.target)
			}
		}
	}
	slices.Sort(s.SourcePaths)
	s.SourcePaths = slices.Compact(s.SourcePaths)
	return s
}

// PythonInputFacts retains bounded local input facts for local input
// analysis. It is internal state, never part of the declaration report.
type PythonInputFacts struct {
	PythonInputSelection
	Parsed, Qualified bool
	References        []Reference
}

func pythonInputFacts(d *Document) PythonInputFacts {
	if d == nil || !d.Parsed || d.Project == nil {
		return PythonInputFacts{}
	}
	facts := PythonInputFacts{Parsed: true, PythonInputSelection: PythonInputs(d)}
	for i := range facts.Patterns {
		facts.Patterns[i] = strings.Clone(facts.Patterns[i])
	}
	for i := range facts.SourcePaths {
		facts.SourcePaths[i] = strings.Clone(facts.SourcePaths[i])
	}
	for _, diag := range d.Diagnostics {
		if diag.Code != "python-requirements-constraint" {
			facts.Qualified = true
		}
	}
	return facts
}

// pythonFactSelectionCost accounts for retained text and slice/map overhead.
func pythonFactSelectionCost(name string, facts PythonInputFacts) int {
	cost := len(name) + 256
	for _, value := range facts.Patterns {
		cost += len(value) + 32
	}
	for _, value := range facts.SourcePaths {
		cost += len(value) + 32
	}
	return cost
}

func pythonInputReference(kind string) bool {
	switch kind {
	case "python-requirements-include", "python-constraint", "python-path-dependency", "python-backend-path", "uv-source-path", "uv-local-dependency":
		return true
	}
	return false
}
