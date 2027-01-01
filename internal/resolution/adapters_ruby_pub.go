package resolution

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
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
		if resolutionrules.MemberRole("ruby", name) == "" {
			continue
		}
		p := a.newPlan("ruby", name)
		a.rubyInputs(p, name, map[string]bool{}, 0)
		switch path.Base(name) {
		case "Gemfile":
			a.optional(p, path.Join(path.Dir(name), "Gemfile.lock"), "lockfile")
		case "gems.rb":
			a.optional(p, path.Join(path.Dir(name), "gems.locked"), "lockfile")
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
	a.parsed(p, doc)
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
			if resolutionrules.MemberRole("ruby", target) == "" {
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
	name, resolution string
	workspace, paths []string
	valid, qualified bool
}

// Decode into a mapping before selecting strings. YAML's typed decoder
// otherwise coerces numbers and booleans into apparent names and paths.
func readPubManifest(f AdapterFile) pubManifest {
	var raw map[string]any
	if f.Status != "complete" || decodeAdapterYAML(f.Data, &raw) != nil {
		return pubManifest{}
	}
	var m pubManifest
	m.name, _ = raw["name"].(string)
	if value, present := raw["resolution"]; present {
		m.resolution, _ = value.(string)
		if m.resolution != "workspace" {
			return pubManifest{}
		}
	}
	if value, present := raw["workspace"]; present {
		members, invalid := stringPatterns(value)
		if invalid {
			return pubManifest{}
		}
		m.workspace = members
	}
	doc := declarations.ParseDart(f.Path, f.Data)
	m.valid = doc != nil && doc.Parsed && doc.Project != nil
	m.qualified = m.valid && len(doc.Diagnostics) > 0
	for _, section := range []string{"dependencies", "dev_dependencies", "dependency_overrides"} {
		data, present := raw[section]
		if !present {
			continue
		}
		deps, ok := data.(map[string]any)
		if !ok {
			m.qualified = true
			continue
		}
		for _, entry := range deps {
			dep, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			if value, present := dep["path"]; present {
				local, ok := value.(string)
				if !ok {
					m.qualified = true
					continue
				}
				m.paths = append(m.paths, local)
			}
		}
	}
	slices.Sort(m.paths)
	m.paths = slices.Compact(m.paths)
	return m
}

func (a *adapterInventory) pubPlans() []*adapterPlan {
	manifests := map[string]pubManifest{}
	ids := []string{}
	for _, name := range a.paths {
		if a.limited {
			break
		}
		if path.Base(name) != "pubspec.yaml" {
			continue
		}
		ids = append(ids, name)
		manifests[name] = readPubManifest(a.files[name])
		if !manifests[name].valid {
			a.unreadRoots[path.Dir(name)] = true
		}
	}
	plans := []*adapterPlan{}
	claimed := map[string]bool{}
	for _, root := range ids {
		if a.limited {
			break
		}
		m := manifests[root]
		if len(m.workspace) == 0 {
			continue
		}
		p := a.newPlan("pub", root)
		a.pubInputs(p, root, manifests, map[string]bool{}, 0)
		if len(m.workspace) > declarations.MaxPatterns {
			a.partial(p, "workspace_pattern_limit")
			p.unit.Coverage.LocalMembership = "partial"
			m.workspace = m.workspace[:declarations.MaxPatterns]
		}
		// Validate all identities before assigning any members: duplicate package
		// names or repeated entries do not establish a unique workspace.
		identityCount := map[string]int{}
		targetCount := map[string]int{}
		identityCount[m.name]++
		for _, raw := range m.workspace {
			if a.limited || !a.charge() {
				break
			}
			target, ok := localTarget(root, raw, "pubspec.yaml")
			if ok && manifests[target].valid {
				targetCount[target]++
				identityCount[manifests[target].name]++
			}
		}
		if !pubPackageName.MatchString(m.name) || identityCount[m.name] > 1 {
			a.partial(p, "pub_workspace_identity_ambiguous")
			p.unit.Coverage.LocalMembership = "partial"
		}
		for _, raw := range m.workspace {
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
			if !manifests[target].valid {
				a.partial(p, "workspace_member_uninspected")
				p.unit.Coverage.LocalMembership = "partial"
				continue
			}
			if targetCount[target] > 1 || !pubPackageName.MatchString(manifests[target].name) || identityCount[manifests[target].name] > 1 || !pubPackageName.MatchString(m.name) {
				a.partial(p, "pub_workspace_identity_ambiguous")
				p.unit.Coverage.LocalMembership = "partial"
				continue
			}
			if manifests[target].resolution != "workspace" {
				a.partial(p, "pub_member_resolution_unconfirmed")
				p.unit.Coverage.LocalMembership = "partial"
				continue
			}
			p.unit.Members = append(p.unit.Members, target)
			claimed[target] = true
			a.relation(p, root, target, "workspace-member")
			a.pubInputs(p, target, manifests, map[string]bool{}, 0)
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
		if len(manifests[name].workspace) > 0 {
			continue
		}
		p := a.newPlan("pub", name)
		a.pubInputs(p, name, manifests, map[string]bool{}, 0)
		if manifests[name].resolution == "workspace" {
			a.partial(p, "pub_workspace_owner_unknown")
			p.unit.Coverage.LocalMembership = "partial"
		}
		plans = append(plans, p)
	}
	return plans
}
func (a *adapterInventory) pubInputs(p *adapterPlan, name string, manifests map[string]pubManifest, active map[string]bool, depth int) {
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
	if !manifests[name].valid {
		a.partial(p, "unsupported_pub_yaml")
		p.unit.Coverage.LocalMembership = "partial"
		return
	}
	if !pubPackageName.MatchString(manifests[name].name) {
		a.partial(p, "invalid_pub_package_identity")
		p.unit.Coverage.LocalMembership = "partial"
	}
	// A workspace root owns the shared lock; a standalone package owns its local
	// lock. A member lock is conflicting evidence, never another restore result.
	if name == p.unit.Members[0] {
		lock := path.Join(path.Dir(name), "pubspec.lock")
		if f, ok := a.files[lock]; ok && a.add(p, lock, "lockfile") {
			if f.lockReason != "" {
				a.partial(p, f.lockReason)
			}
		}
	} else if _, ok := a.files[path.Join(path.Dir(name), "pubspec.lock")]; ok {
		a.optional(p, path.Join(path.Dir(name), "pubspec.lock"), "nested-lock")
		a.partial(p, "nested_lock_ownership")
	}
	a.optional(p, path.Join(path.Dir(name), "pubspec_overrides.yaml"), "override-input")
	if _, ok := a.files[path.Join(path.Dir(name), "pubspec_overrides.yaml")]; ok {
		a.partial(p, "pub_overrides_unmodeled")
	}
	m := manifests[name]
	if m.qualified {
		a.partial(p, "qualified_declaration_syntax")
	}
	for _, raw := range m.paths {
		if !a.charge() {
			return
		}
		target, ok := localTarget(name, raw, "pubspec.yaml")
		if !ok {
			a.external(p, name, "pub-path-dependency", "outside_selected_inventory")
			continue
		}
		a.relation(p, name, target, "pub-path-dependency")
		a.pubInputs(p, target, manifests, active, depth+1)
	}
}
