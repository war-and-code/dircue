package resolution

import (
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// readPythonNamespaceFacts handles requirements includes and tool-specific
// dependency tables. The caller verifies the selected bytes and digest.
func readPythonNamespaceFacts(f AdapterFile, budget, textBudget *int) namespaceFacts {
	out := namespaceFacts{}
	if path.Base(f.Path) != "pyproject.toml" {
		d := declarations.ParsePythonRequirements(f.Path, f.Data)
		if d == nil || !d.Parsed || d.Project == nil {
			out.partial = true
			return out
		}
		for _, diagnostic := range d.Diagnostics {
			if diagnostic.Code != "python-requirements-constraint" {
				out.partial = true
			}
		}
		for _, req := range d.Project.Requirements {
			if req.Kind != "python-dependency" {
				continue
			}
			name := pythonName.FindString(req.Value)
			if name == "" {
				out.partial = true
				continue
			}
			if !out.add(req.Kind, req.Value, name, budget, textBudget) {
				break
			}
		}
		return out
	}
	obj, err := declarations.ValidateTOML(f.Data)
	if err != nil {
		out.partial = true
		return out
	}
	rawTool, present := obj["tool"]
	if !present {
		return out
	}
	tool, ok := rawTool.(map[string]any)
	if !ok {
		out.partial = true
		return out
	}
	// These tools can supply dependencies dynamically or through tool-specific
	// metadata. Until modeled, do not claim complete dependency coverage.
	for _, key := range []string{"pdm", "hatch", "flit", "setuptools"} {
		if _, exists := tool[key]; exists {
			out.partial = true
		}
	}
	rawPoetry, present := tool["poetry"]
	if !present {
		return out
	}
	poetry, ok := rawPoetry.(map[string]any)
	if !ok {
		out.partial = true
		return out
	}
	addTable := func(raw any) {
		table, ok := raw.(map[string]any)
		if !ok {
			out.partial = true
			return
		}
		if len(table) > *budget {
			out.partial = true
			return
		}
		*budget -= len(table)
		for _, name := range slices.Sorted(maps.Keys(table)) {
			if strings.EqualFold(name, "python") {
				continue
			}
			if len(name) > declarations.MaxStringBytes || !namespaceID.MatchString(name) {
				out.partial = true
				continue
			}
			if _, ok := table[name].(string); !ok {
				out.partial = true
			}
			if !out.add("python-dependency", name, name, budget, textBudget) {
				return
			}
		}
	}
	for _, key := range []string{"dependencies", "dev-dependencies"} {
		if raw, ok := poetry[key]; ok {
			addTable(raw)
		}
	}
	if raw, ok := poetry["group"]; ok {
		groups, ok := raw.(map[string]any)
		if !ok {
			out.partial = true
			return out
		}
		if len(groups) > *budget {
			out.partial = true
			return out
		}
		*budget -= len(groups)
		for _, name := range slices.Sorted(maps.Keys(groups)) {
			group, ok := groups[name].(map[string]any)
			if !ok {
				out.partial = true
				continue
			}
			if raw, ok := group["dependencies"]; ok {
				addTable(raw)
			}
			if _, ok := group["include-groups"]; ok {
				out.partial = true
			}
		}
	}
	return out
}

// pythonRequirementPaths excludes constraint-only branches, even when they
// contain -r directives. A path reachable both ways remains a dependency input.
func pythonRequirementPaths(u *mapdoc.ResolutionUnit) map[string]bool {
	root := strings.TrimPrefix(u.ID, "python:")
	base := path.Base(root)
	if text, _ := resolutionrules.RequirementsPath(root); !text || strings.HasPrefix(base, "constraints") {
		return nil
	}
	children := map[string][]string{}
	for _, edge := range u.Relationships {
		if edge.Kind == "python-requirements-include" {
			children[edge.From] = append(children[edge.From], edge.To)
		}
	}
	seen := map[string]bool{root: true}
	queue := []string{root}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, next := range children[p] {
			if !seen[next] {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
	return seen
}
