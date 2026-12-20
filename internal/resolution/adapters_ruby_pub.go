package resolution

import (
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/war-and-code/dircue/internal/declarations"
)

var rubyEvalGemfile = regexp.MustCompile(`^eval_gemfile\s*(?:\(\s*)?["']([^"']+)["']\s*\)?\s*$`)

func (a *adapterInventory) rubyPlans() []*adapterPlan {
	plans := []*adapterPlan{}
	for _, name := range a.paths {
		if path.Base(name) != "Gemfile" && path.Ext(name) != ".gemspec" {
			continue
		}
		p := a.newPlan("ruby", name)
		a.rubyInputs(p, name, map[string]bool{}, 0)
		if path.Base(name) == "Gemfile" {
			a.optional(p, path.Join(path.Dir(name), "Gemfile.lock"), "lockfile")
		}
		plans = append(plans, p)
	}
	return plans
}
func (a *adapterInventory) rubyInputs(p *adapterPlan, name string, active map[string]bool, depth int) {
	if depth > 64 {
		a.partial(p, "input_depth_limit")
		return
	}
	if active[name] {
		a.partial(p, "input_cycle")
		return
	}
	if !a.add(p, name, "manifest-or-gemspec") {
		return
	}
	if p.visited[name] {
		return
	}
	p.visited[name] = true
	active[name] = true
	defer delete(active, name)
	doc := declarations.ParseRuby(name, a.files[name].Data)
	if doc == nil && path.Base(name) != "Gemfile" && path.Ext(name) != ".gemspec" {
		doc = declarations.ParseRuby(path.Join(path.Dir(name), "Gemfile"), a.files[name].Data)
	}
	a.parsed(p, name, doc)
	// The static parser observes gem declarations but cannot establish that Ruby
	// did not dynamically load another dependency input. Keep evaluation unknown.
	a.partial(p, "ruby_evaluation_unevaluated")
	for _, line := range strings.Split(string(a.files[name].Data), "\n") {
		line = strings.TrimSpace(line)
		if m := rubyEvalGemfile.FindStringSubmatch(line); m != nil {
			target, ok := localTarget(name, m[1], "")
			if !ok {
				a.external(p, name, "eval-gemfile", "outside_selected_inventory")
				continue
			}
			a.relation(p, name, target, "eval-gemfile")
			a.rubyInputs(p, target, active, depth+1)
		}
		if line == "gemspec" {
			for _, target := range a.paths {
				if !a.charge() {
					break
				}
				if path.Dir(target) == path.Dir(name) && path.Ext(target) == ".gemspec" {
					a.relation(p, name, target, "gemspec")
					a.rubyInputs(p, target, active, depth+1)
				}
			}
		} else if strings.HasPrefix(line, "gemspec ") {
			a.external(p, name, "gemspec", "unsupported_gemspec_selection")
		}
	}
}

type pubManifest struct {
	Name, Resolution string
	Workspace        []string
	Dependencies     map[string]any `yaml:"dependencies"`
	DevDependencies  map[string]any `yaml:"dev_dependencies"`
	Overrides        map[string]any `yaml:"dependency_overrides"`
}

func (a *adapterInventory) pubPlans() []*adapterPlan {
	manifests := map[string]pubManifest{}
	valid := map[string]bool{}
	ids := []string{}
	for _, name := range a.paths {
		if path.Base(name) != "pubspec.yaml" {
			continue
		}
		ids = append(ids, name)
		var m pubManifest
		f := a.files[name]
		valid[name] = f.Status == "complete" && decodeAdapterYAML(f.Data, &m) == nil
		manifests[name] = m
	}
	plans := []*adapterPlan{}
	claimed := map[string]bool{}
	for _, root := range ids {
		m := manifests[root]
		if len(m.Workspace) == 0 {
			continue
		}
		p := a.newPlan("pub", root)
		a.pubInputs(p, root, manifests, valid, map[string]bool{}, 0)
		if len(m.Workspace) > 128 {
			a.partial(p, "workspace_pattern_limit")
			m.Workspace = m.Workspace[:128]
		}
		for _, raw := range m.Workspace {
			target, ok := localTarget(root, raw, "pubspec.yaml")
			if !ok {
				a.external(p, root, "workspace-member", "unsupported_pub_workspace_path")
				continue
			}
			a.add(p, target, "workspace-member")
			if !valid[target] {
				a.partial(p, "workspace_member_uninspected")
				p.unit.Coverage.LocalMembership = "partial"
				continue
			}
			if manifests[target].Resolution != "workspace" {
				a.partial(p, "pub_member_resolution_unconfirmed")
			}
			p.unit.Members = append(p.unit.Members, target)
			claimed[target] = true
			a.relation(p, root, target, "workspace-member")
			a.pubInputs(p, target, manifests, valid, map[string]bool{}, 0)
		}
		plans = append(plans, p)
	}
	for _, name := range ids {
		if claimed[name] {
			continue
		}
		if len(manifests[name].Workspace) > 0 {
			continue
		}
		p := a.newPlan("pub", name)
		a.pubInputs(p, name, manifests, valid, map[string]bool{}, 0)
		if manifests[name].Resolution == "workspace" {
			a.partial(p, "pub_workspace_owner_unknown")
			p.unit.Coverage.LocalMembership = "partial"
		}
		plans = append(plans, p)
	}
	return plans
}
func (a *adapterInventory) pubInputs(p *adapterPlan, name string, manifests map[string]pubManifest, valid map[string]bool, active map[string]bool, depth int) {
	if depth > 64 {
		a.partial(p, "input_depth_limit")
		return
	}
	if active[name] {
		a.partial(p, "input_cycle")
		return
	}
	if !a.add(p, name, "manifest") {
		return
	}
	if p.visited[name] {
		return
	}
	p.visited[name] = true
	active[name] = true
	defer delete(active, name)
	if !valid[name] {
		a.partial(p, "unsupported_pub_yaml")
		return
	}
	// A workspace root owns the shared lock; a standalone package owns its local
	// lock. A member lock is conflicting evidence, never another restore result.
	if name == p.unit.Members[0] {
		a.optional(p, path.Join(path.Dir(name), "pubspec.lock"), "lockfile")
	} else if _, ok := a.files[path.Join(path.Dir(name), "pubspec.lock")]; ok {
		a.optional(p, path.Join(path.Dir(name), "pubspec.lock"), "nested-lock")
		a.partial(p, "nested_lock_ownership")
	}
	a.optional(p, path.Join(path.Dir(name), "pubspec_overrides.yaml"), "override-input")
	if _, ok := a.files[path.Join(path.Dir(name), "pubspec_overrides.yaml")]; ok {
		a.partial(p, "pub_overrides_unmodeled")
	}
	doc := declarations.ParseDart(name, a.files[name].Data)
	a.parsed(p, name, doc)
	m := manifests[name]
	for _, deps := range []map[string]any{m.Dependencies, m.DevDependencies, m.Overrides} {
		keys := []string{}
		for key := range deps {
			keys = append(keys, key)
		}
		sortStrings(keys)
		for _, key := range keys {
			entry, ok := deps[key].(map[string]any)
			if !ok {
				continue
			}
			raw, ok := entry["path"].(string)
			if !ok {
				continue
			}
			target, ok := localTarget(name, raw, "pubspec.yaml")
			if !ok {
				a.external(p, name, "pub-path-dependency", "outside_selected_inventory")
				continue
			}
			a.relation(p, name, target, "pub-path-dependency")
			a.pubInputs(p, target, manifests, valid, active, depth+1)
		}
	}
}
func sortStrings(s []string) { sort.Strings(s) }
