package resolution

import (
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/war-and-code/dircue/internal/declarations"
)

var pubPackageName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
var rubyEvalGemfile = regexp.MustCompile(`^eval_gemfile\s*(?:\(\s*("[^"\\#]+"|'[^'\\#]+')\s*\)|("[^"\\#]+"|'[^'\\#]+'))\s*$`)
var rubySimpleLine = regexp.MustCompile(`^(?:source|gem|ruby)\s+(?:"[^"\\#]*"|'[^'\\#]*')(?:\s*,\s*(?:"[^"\\#]*"|'[^'\\#]*'))*\s*$`)

func (a *adapterInventory) rubyPlans() []*adapterPlan {
	plans := []*adapterPlan{}
	for _, name := range a.paths {
		if a.limited {
			break
		}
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
	// Do not infer calls from lines inside Ruby strings, heredocs or comments.
	// Only a small complete line grammar establishes that all lines are code.
	lines := strings.Split(string(a.files[name].Data), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || line == "gemspec" || rubyEvalGemfile.MatchString(line) || rubySimpleLine.MatchString(line) {
			continue
		}
		return
	}
	for _, line := range lines {
		if a.limited || !a.charge() {
			return
		}
		line = strings.TrimSpace(line)
		if m := rubyEvalGemfile.FindStringSubmatch(line); m != nil {
			quoted := m[1]
			if quoted == "" {
				quoted = m[2]
			}
			target, ok := localTarget(name, quoted[1:len(quoted)-1], "")
			if !ok {
				a.external(p, name, "eval-gemfile", "outside_selected_inventory")
				continue
			}
			if !IsAdapterInput(target) {
				a.external(p, name, "eval-gemfile", "unsupported_ruby_include_path")
				continue
			}
			a.relation(p, name, target, "eval-gemfile")
			a.rubyInputs(p, target, active, depth+1)
		}
		if line == "gemspec" {
			for _, target := range a.paths {
				if a.limited || !a.charge() {
					return
				}
				if path.Dir(target) == path.Dir(name) && path.Ext(target) == ".gemspec" {
					a.relation(p, name, target, "gemspec")
					a.rubyInputs(p, target, active, depth+1)
				}
			}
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
		if a.limited {
			break
		}
		if path.Base(name) != "pubspec.yaml" {
			continue
		}
		ids = append(ids, name)
		var m pubManifest
		f := a.files[name]
		valid[name] = f.Status == "complete" && decodeAdapterYAML(f.Data, &m) == nil
		if !valid[name] {
			m = pubManifest{}
		}
		manifests[name] = m
	}
	plans := []*adapterPlan{}
	claimed := map[string]bool{}
	for _, root := range ids {
		if a.limited {
			break
		}
		m := manifests[root]
		if len(m.Workspace) == 0 {
			continue
		}
		p := a.newPlan("pub", root)
		a.pubInputs(p, root, manifests, valid, map[string]bool{}, 0)
		if len(m.Workspace) > 128 {
			a.partial(p, "workspace_pattern_limit")
			p.unit.Coverage.LocalMembership = "partial"
			m.Workspace = m.Workspace[:128]
		}
		// Validate all identities before assigning any members: duplicate package
		// names or repeated entries do not establish a unique workspace.
		identityCount := map[string]int{}
		targetCount := map[string]int{}
		identityCount[m.Name]++
		for _, raw := range m.Workspace {
			if a.limited || !a.charge() {
				break
			}
			target, ok := localTarget(root, raw, "pubspec.yaml")
			if ok && valid[target] {
				targetCount[target]++
				identityCount[manifests[target].Name]++
			}
		}
		if !pubPackageName.MatchString(m.Name) || identityCount[m.Name] > 1 {
			a.partial(p, "pub_workspace_identity_ambiguous")
			p.unit.Coverage.LocalMembership = "partial"
		}
		for _, raw := range m.Workspace {
			if a.limited || !a.charge() {
				break
			}
			target, ok := localTarget(root, raw, "pubspec.yaml")
			if !ok || target == root || (path.Dir(root) != "." && !strings.HasPrefix(target, path.Dir(root)+"/")) {
				a.external(p, root, "workspace-member", "unsupported_pub_workspace_path")
				p.unit.Coverage.LocalMembership = "partial"
				continue
			}
			a.add(p, target, "workspace-member")
			if !valid[target] {
				a.partial(p, "workspace_member_uninspected")
				p.unit.Coverage.LocalMembership = "partial"
				continue
			}
			if targetCount[target] > 1 || !pubPackageName.MatchString(manifests[target].Name) || identityCount[manifests[target].Name] > 1 || !pubPackageName.MatchString(m.Name) {
				a.partial(p, "pub_workspace_identity_ambiguous")
				p.unit.Coverage.LocalMembership = "partial"
				continue
			}
			if manifests[target].Resolution != "workspace" {
				a.partial(p, "pub_member_resolution_unconfirmed")
				p.unit.Coverage.LocalMembership = "partial"
				continue
			}
			p.unit.Members = append(p.unit.Members, target)
			claimed[target] = true
			a.relation(p, root, target, "workspace-member")
			a.pubInputs(p, target, manifests, valid, map[string]bool{}, 0)
		}
		plans = append(plans, p)
	}
	for _, name := range ids {
		if a.limited {
			break
		}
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
		p.unit.Coverage.LocalMembership = "partial"
		return
	}
	if !pubPackageName.MatchString(manifests[name].Name) {
		a.partial(p, "invalid_pub_package_identity")
		p.unit.Coverage.LocalMembership = "partial"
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
		if a.limited {
			return
		}
		keys := []string{}
		for key := range deps {
			keys = append(keys, key)
		}
		sortStrings(keys)
		for _, key := range keys {
			if a.limited || !a.charge() {
				return
			}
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
