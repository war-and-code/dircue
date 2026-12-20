package declarations

import "slices"

// PythonInputSelection exposes only the uv membership and local source facts
// needed to select files. It uses the same bounded parse as the declarations.
type PythonInputSelection struct {
	Workspace, MembershipPartial       bool
	Patterns                           []string
	SourcePaths                        []string
	ConditionalSource, WorkspaceSource bool
}

func PythonInputs(d *Document) PythonInputSelection {
	data, ok := d.Data.(*pythonData)
	if !ok {
		return PythonInputSelection{}
	}
	if !data.managed {
		return PythonInputSelection{MembershipPartial: data.workspace || len(data.sources) > 0}
	}
	s := PythonInputSelection{Workspace: data.workspace, MembershipPartial: data.invalidMembers || data.invalidPatterns || d.limited}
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
