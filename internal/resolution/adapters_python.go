package resolution

import (
	"path"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
)

func (a *adapterInventory) pythonPlans() []*adapterPlan {
	plans := []*adapterPlan{}
	a.python = make(map[string]pythonManifest)
	// Named locks such as pylock.dev.toml have no fixed path to look up.
	a.pylocks = map[string][]string{}
	for _, name := range a.paths {
		if base := path.Base(name); base != "pylock.toml" && resolutionrules.Pylock(base) {
			a.pylocks[path.Dir(name)] = append(a.pylocks[path.Dir(name)], base)
		}
	}
	parents := map[string][]*adapterPlan{}
	uncertain := map[string]bool{}
	// A uv workspace groups only explicitly listed selected pyprojects. Other
	// requirements environments remain separate units even in the same directory.
	for _, root := range a.paths {
		if path.Base(root) != "pyproject.toml" {
			continue
		}
		p := a.newPlan("python", root)
		a.pythonInputs(p, root, map[string]bool{}, 0)
		a.pythonAdjacent(p, root)
		info := a.python[root]
		if !info.parsed || info.MembershipPartial {
			p.unit.Coverage.LocalMembership = "partial"
			a.partial(p, "workspace_uninspected_or_invalid")
		}
		if info.Workspace && len(info.Patterns) > 0 {
			patterns := info.Patterns
			if _, _, unsupported := a.patterns(patterns, "."); unsupported {
				a.partial(p, "unsupported_workspace_pattern")
				p.unit.Coverage.LocalMembership = "partial"
			}
			if len(patterns) > declarations.MaxPatterns {
				a.partial(p, "workspace_pattern_limit")
				p.unit.Coverage.LocalMembership = "partial"
				patterns = patterns[:declarations.MaxPatterns]
			}
			for _, target := range a.paths {
				if !a.charge() {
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
					p.unit.Coverage.LocalMembership = "partial"
				}
				if excluded {
					a.relation(p, root, target, "workspace-excluded")
				}
				if match && !excluded {
					p.unit.Members = append(p.unit.Members, target)
					parents[target] = append(parents[target], p)
					a.relation(p, root, target, "workspace-member")
					a.pythonInputs(p, target, map[string]bool{}, 0)
					a.pythonAdjacent(p, target)
				}
			}
		}
		if p.unit.Coverage.LocalMembership == "partial" {
			uncertain[path.Dir(root)] = true
		}
		plans = append(plans, p)
	}
	for _, p := range plans {
		a.qualifyUncertainAncestor(p, uncertain)
	}
	// Suppress standalone pyproject units selected by one containing uv workspace;
	// explicit nested workspace roots remain competing ownership claims.
	filtered := plans[:0]
	for _, p := range plans {
		root := p.unit.Members[0]
		if p.unit.Coverage.LocalMembership == "partial" {
			for _, parent := range parents[root] {
				parent.unit.Coverage.LocalMembership = "partial"
				a.partial(parent, "workspace_member_uninspected")
			}
		}
		if len(parents[root]) > 0 && !a.python[root].Workspace {
			continue
		}
		filtered = append(filtered, p)
	}
	plans = filtered
	for _, name := range a.paths {
		base := path.Base(name)
		_, requirements := resolutionrules.RequirementsPath(name)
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
	bases := []string{"uv.toml", "uv.lock", "poetry.lock", "pdm.lock", "pylock.toml"}
	if path.Base(name) == "Pipfile" {
		bases = []string{"Pipfile.lock"}
	} else {
		bases = append(bases, a.pylocks[dir]...)
		a.pythonBuildInputs(p, name)
	}
	for _, base := range bases {
		if !a.charge() {
			return
		}
		target := path.Join(dir, base)
		if !a.has(target) {
			continue
		}
		if (strings.HasSuffix(base, ".lock") || resolutionrules.Pylock(base)) && name != p.unit.Members[0] {
			a.partial(p, "nested_lock_ownership")
		}
		if !a.add(p, target, "environment-input") {
			continue
		}
		if base == "pdm.lock" || resolutionrules.Pylock(base) {
			a.partial(p, "unsupported_python_lockfile")
		}
		if base == "uv.toml" {
			// We don't model all uv settings. Only version-affecting keys
			// (or an unreadable configuration) also prevent direct matches.
			f := a.files[target]
			cfg, err := declarations.ValidateTOML(f.Data)
			if f.Status != "complete" || err != nil || cfg["override-dependencies"] != nil ||
				cfg["constraint-dependencies"] != nil || cfg["exclude-dependencies"] != nil ||
				cfg["sources"] != nil || cfg["dependency-metadata"] != nil {
				a.versionCondition(p, target, "unsupported_python_environment_syntax")
			} else {
				a.partial(p, "unsupported_python_environment_syntax")
			}
		}
		if reason := a.files[target].lockReason; reason != "" {
			a.partial(p, reason)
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
	info, ok := a.python[name]
	if !ok {
		if facts := a.files[name].PythonFacts; facts != nil && base == "pyproject.toml" {
			info = pythonManifest{PythonInputSelection: facts.PythonInputSelection, parsed: facts.Parsed, qualified: facts.Qualified, refs: append([]declarations.Reference(nil), facts.References...)}
			for _, target := range info.SourcePaths {
				info.refs = append(info.refs, declarations.Reference{Kind: "uv-source-path", Target: target})
			}
		} else {
			info = readPythonManifest(name, a.files[name].Data)
		}
		a.python[name] = info
	}
	if !info.parsed {
		a.partial(p, "unsupported_manifest_syntax")
		return
	}
	if info.qualified {
		a.partial(p, "qualified_declaration_syntax")
	}
	if base == "Pipfile" {
		a.partial(p, "unsupported_python_environment_syntax")
	}
	if base == "setup.py" {
		a.partial(p, "python_setup_unevaluated")
	}
	if info.Overrides {
		a.versionCondition(p, name, "uv_override_dependencies_unevaluated")
	}
	if info.Constraints {
		a.versionCondition(p, name, "uv_constraint_dependencies_unevaluated")
	}
	if info.ExcludesDependencies {
		a.versionCondition(p, name, "uv_exclude_dependencies_unevaluated")
	}
	if info.Sources {
		a.versionCondition(p, name, "uv_sources_unevaluated")
	}
	if info.ConditionalSource {
		a.partial(p, "conditional_uv_source")
	}
	if info.WorkspaceSource {
		a.partial(p, "uv_workspace_source_unresolved")
	}
	refs := info.refs
	type link struct{ kind, target string }
	seenRefs := map[link]bool{}
	for _, r := range refs {
		if !a.charge() {
			return
		}
		key := link{r.Kind, r.Target}
		if seenRefs[key] {
			continue
		}
		seenRefs[key] = true
		switch r.Kind {
		case "python-requirements-include", "python-constraint":
			targetIsText, _ := resolutionrules.RequirementsPath(r.Target)
			if !targetIsText {
				a.external(p, name, r.Kind, "outside_selected_inventory")
				continue
			}
			a.relation(p, name, r.Target, r.Kind)
			a.pythonInputs(p, r.Target, active, depth+1)
		case "python-path-dependency", "python-backend-path", "uv-source-path", "uv-local-dependency":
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
			if path.Base(r.Target) == "pyproject.toml" {
				a.pythonBuildInputs(p, r.Target)
			}
		}
	}
}

// Shared source and include files are parsed once, even when many roots
// consume them. Retain selected facts only, not the full declaration model.
type pythonManifest struct {
	declarations.PythonInputSelection
	parsed, qualified bool
	refs              []declarations.Reference
}

func readPythonManifest(name string, data []byte) pythonManifest {
	text, _ := resolutionrules.RequirementsPath(name)
	var doc *declarations.Document
	switch {
	case text:
		doc = declarations.ParsePythonRequirements(name, data)
	case path.Base(name) == "Pipfile":
		doc = declarations.ParsePipfile(name, data)
	default:
		doc = declarations.ParsePython(name, data)
	}
	if doc == nil || !doc.Parsed || doc.Project == nil {
		return pythonManifest{}
	}
	m := pythonManifest{parsed: true, PythonInputSelection: declarations.PythonInputs(doc)}
	for _, diag := range doc.Diagnostics {
		if diag.Code != "python-requirements-constraint" {
			m.qualified = true
		}
	}
	for _, r := range doc.Project.References {
		if !text || r.Kind != "python-requirements-include" {
			m.refs = append(m.refs, r)
		}
	}
	if text {
		for kind, target := range RequirementsLinks(name, data) {
			if len(m.refs) >= declarations.MaxObservationsPerManifest {
				m.qualified = true
				break
			}
			m.refs = append(m.refs, declarations.Reference{Kind: kind, Target: target})
		}
	}
	for _, target := range m.SourcePaths {
		m.refs = append(m.refs, declarations.Reference{Kind: "uv-source-path", Target: target})
	}
	return m
}

// Local source packages can use legacy build metadata alongside pyproject.toml.
// Their own lockfiles do not govern the importing environment.
func (a *adapterInventory) pythonBuildInputs(p *adapterPlan, name string) {
	for _, base := range []string{"setup.py", "setup.cfg"} {
		if !a.charge() {
			return
		}
		target := path.Join(path.Dir(name), base)
		if _, ok := a.files[target]; !ok || target == name {
			continue
		}
		a.add(p, target, "environment-input")
		if base == "setup.py" {
			a.partial(p, "python_setup_unevaluated")
		} else {
			a.partial(p, "unsupported_python_environment_syntax")
		}
	}
}
