package resolution

import (
	"path"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/war-and-code/dircue/internal/declarations"
)

func (a *adapterInventory) pythonPlans() []*adapterPlan {
	plans := []*adapterPlan{}
	claimed := map[string]bool{}
	// A uv workspace groups only explicitly listed selected pyprojects. Other
	// requirements environments remain separate units even in the same directory.
	for _, root := range a.paths {
		if path.Base(root) != "pyproject.toml" {
			continue
		}
		f := a.files[root]
		p := a.newPlan("python", root)
		a.pythonInputs(p, root, map[string]bool{}, 0)
		a.pythonAdjacent(p, root)
		var raw struct {
			Tool struct {
				UV struct {
					Workspace struct{ Members, Exclude []string } `toml:"workspace"`
				} `toml:"uv"`
			} `toml:"tool"`
		}
		if f.Status == "complete" && validPythonTOML(f.Data, &raw) {
			patterns := append([]string{}, raw.Tool.UV.Workspace.Members...)
			for _, ex := range raw.Tool.UV.Workspace.Exclude {
				patterns = append(patterns, "!"+ex)
			}
			if _, _, unsupported := a.patterns(patterns, "."); unsupported {
				a.partial(p, "unsupported_workspace_pattern")
			}
			if len(patterns) > 128 {
				a.partial(p, "workspace_pattern_limit")
				patterns = patterns[:128]
			}
			for _, target := range a.paths {
				if len(patterns) == 0 || !a.charge() {
					break
				}
				if target == root || path.Base(target) != "pyproject.toml" {
					continue
				}
				rel, ok := relativeUnder(path.Dir(root), path.Dir(target))
				if !ok {
					continue
				}
				match, excluded, unsupported := a.patterns(patterns, rel)
				if unsupported {
					a.partial(p, "unsupported_workspace_pattern")
				}
				if excluded {
					a.relation(p, root, target, "workspace-excluded")
				}
				if match && !excluded {
					p.unit.Members = append(p.unit.Members, target)
					claimed[target] = true
					a.relation(p, root, target, "workspace-member")
					a.pythonInputs(p, target, map[string]bool{}, 0)
					a.pythonAdjacent(p, target)
				}
			}
		}
		plans = append(plans, p)
	}
	// Suppress standalone pyproject units selected by one containing uv workspace;
	// explicit nested workspace roots remain competing ownership claims.
	filtered := []*adapterPlan{}
	for _, p := range plans {
		root := p.unit.Members[0]
		if claimed[root] && len(p.unit.Members) == 1 {
			continue
		}
		filtered = append(filtered, p)
	}
	plans = filtered
	for _, name := range a.paths {
		base := path.Base(name)
		_, requirements := RequirementsPath(name)
		if requirements {
			p := a.newPlan("python", name)
			a.pythonInputs(p, name, map[string]bool{}, 0)
			plans = append(plans, p)
			continue
		}
		if base != "setup.py" && base != "setup.cfg" && base != "Pipfile" {
			continue
		}
		dir := path.Dir(name)
		if _, ok := a.files[path.Join(dir, "pyproject.toml")]; ok && base != "Pipfile" {
			continue
		}
		if base == "setup.cfg" {
			if _, ok := a.files[path.Join(dir, "setup.py")]; ok {
				continue
			}
		}
		p := a.newPlan("python", name)
		a.pythonInputs(p, name, map[string]bool{}, 0)
		a.pythonAdjacent(p, name)
		plans = append(plans, p)
	}
	return plans
}
func (a *adapterInventory) pythonAdjacent(p *adapterPlan, name string) {
	dir := path.Dir(name)
	bases := []string{"setup.cfg", "setup.py", "uv.toml", "uv.lock", "poetry.lock"}
	if path.Base(name) == "Pipfile" {
		bases = []string{"Pipfile.lock"}
	}
	for _, base := range bases {
		if !a.charge() {
			return
		}
		target := path.Join(dir, base)
		if _, ok := a.files[target]; !ok || target == name {
			continue
		}
		a.add(p, target, "environment-input")
		if strings.HasSuffix(base, ".lock") && name != p.unit.Members[0] {
			a.partial(p, "nested_lock_ownership")
		}
		if base == "setup.py" {
			a.partial(p, "python_setup_unevaluated")
		}
		if base == "uv.toml" || base == "setup.cfg" {
			a.partial(p, "unsupported_python_environment_syntax")
		}
		if strings.HasSuffix(base, ".lock") && base != "Pipfile.lock" {
			if _, err := declarations.ValidateTOML(a.files[target].Data); a.files[target].Status == "complete" && err != nil {
				a.partial(p, "unsupported_lockfile_syntax")
			}
		}
	}
}
func (a *adapterInventory) pythonInputs(p *adapterPlan, name string, active map[string]bool, depth int) {
	if depth > 64 {
		a.partial(p, "input_depth_limit")
		return
	}
	if active[name] {
		a.partial(p, "input_cycle")
		return
	}
	if !a.add(p, name, "manifest-or-include") {
		return
	}
	if p.visited[name] {
		return
	}
	p.visited[name] = true
	active[name] = true
	defer delete(active, name)
	base := path.Base(name)
	if base == "setup.cfg" {
		a.partial(p, "unsupported_python_environment_syntax")
		return
	}
	parseName := name
	isText, _ := RequirementsPath(name)
	if isText {
		parseName = path.Join(path.Dir(name), "requirements.txt")
	}
	doc := declarations.ParsePython(parseName, a.files[name].Data)
	if base == "Pipfile" {
		doc = declarations.ParsePipfile(name, a.files[name].Data)
		// This reader preserves package names but does not resolve local
		// paths, indexes, markers or the interpreter selection.
		a.partial(p, "unsupported_python_environment_syntax")
	}
	if doc != nil {
		filtered := doc.Diagnostics[:0]
		for _, diag := range doc.Diagnostics {
			if diag.Code != "python-requirements-constraint" {
				filtered = append(filtered, diag)
			}
		}
		doc.Diagnostics = filtered
	}
	if !a.parsed(p, doc) {
		return
	}
	if isText {
		for kind, target := range RequirementsLinks(name, a.files[name].Data) {
			if !a.charge() {
				return
			}
			targetIsText, _ := RequirementsPath(target)
			if target == "" || !targetIsText {
				a.external(p, name, kind, "outside_selected_inventory")
				continue
			}
			a.relation(p, name, target, kind)
			a.pythonInputs(p, target, active, depth+1)
		}
	}
	if base == "setup.py" {
		a.partial(p, "python_setup_unevaluated")
	}
	refs := append([]declarations.Reference{}, doc.Project.References...)
	if observed, ok := a.projects[name]; ok {
		refs = append(refs, observed.References...)
	}
	if base == "pyproject.toml" {
		var raw struct {
			Tool struct {
				UV struct {
					Sources map[string]any `toml:"sources"`
				} `toml:"uv"`
			} `toml:"tool"`
		}
		if validPythonTOML(a.files[name].Data, &raw) {
			sourceNames := []string{}
			for name := range raw.Tool.UV.Sources {
				sourceNames = append(sourceNames, name)
			}
			sort.Strings(sourceNames)
			for _, sourceName := range sourceNames {
				if !a.charge() {
					return
				}
				source := raw.Tool.UV.Sources[sourceName]
				sources := []any{source}
				if list, ok := source.([]any); ok {
					sources = list
				}
				for _, source := range sources {
					if !a.charge() {
						return
					}
					entry, ok := source.(map[string]any)
					if !ok {
						continue
					}
					if _, conditional := entry["marker"]; conditional {
						a.partial(p, "conditional_uv_source")
					}
					if workspace, ok := entry["workspace"].(bool); ok && workspace {
						a.partial(p, "uv_workspace_source_unresolved")
					}
					local, ok := entry["path"].(string)
					if !ok {
						continue
					}
					target, ok := localTarget(name, local, "pyproject.toml")
					if !ok {
						a.external(p, name, "uv-source-path", "outside_selected_inventory")
						continue
					}
					refs = append(refs, declarations.Reference{Kind: "uv-source-path", Target: target, State: "declared"})
				}
			}
		}
	}
	seenRefs := map[string]bool{}
	for _, r := range refs {
		if !a.charge() {
			return
		}
		if isText && r.Kind == "python-requirements-include" {
			continue
		}
		if seenRefs[r.Kind+"\x00"+r.Target] {
			continue
		}
		seenRefs[r.Kind+"\x00"+r.Target] = true
		switch r.Kind {
		case "python-requirements-include", "python-path-dependency", "python-backend-path", "uv-source-path", "uv-local-dependency":
			if r.Target == "" {
				a.external(p, name, r.Kind, "unresolved_python_local_input")
				continue
			}
			if !IsAdapterInput(r.Target) {
				a.external(p, name, r.Kind, "unsupported_python_local_input")
				continue
			}
			a.relation(p, name, r.Target, r.Kind)
			a.pythonInputs(p, r.Target, active, depth+1)
		}
	}
}

func validPythonTOML(data []byte, out any) bool {
	_, err := declarations.ValidateTOML(data)
	return err == nil && toml.Unmarshal(data, out) == nil
}
