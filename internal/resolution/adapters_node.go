package resolution

import (
	"bytes"

	"errors"
	"path"
	"sort"
	"strings"

	"github.com/war-and-code/dircue/internal/declarations"
	"github.com/war-and-code/dircue/internal/lockfiles"
	"gopkg.in/yaml.v3"
)

type nodePackage struct {
	name, manager             string
	explicitManager           bool
	patterns                  []string
	workspace, valid, partial bool
}

func (a *adapterInventory) nodePlans() []*adapterPlan {
	packages := map[string]nodePackage{}
	ids := []string{}
	for _, name := range a.paths {
		if path.Base(name) != "package.json" {
			continue
		}
		ids = append(ids, name)
		f := a.files[name]
		n := nodePackage{valid: f.Status == "complete", manager: "npm"}
		if n.valid {
			raw, err := declarations.ValidateJSON(f.Data)
			if err != nil {
				n.valid = false
			} else {
				n.name, _ = raw["name"].(string)
				if manager, ok := raw["packageManager"].(string); ok {
					n.manager = strings.SplitN(manager, "@", 2)[0]
					n.explicitManager = true
				}
				if ws, ok := raw["workspaces"]; ok {
					n.workspace = true
					if object, ok := ws.(map[string]any); ok {
						if len(object) > 1 {
							n.partial = true
						}
						ws = object["packages"]
					}
					n.patterns, n.partial = stringPatterns(ws, n.partial)
				}
				if scripts, ok := raw["scripts"].(map[string]any); ok {
					for _, key := range []string{"preinstall", "install", "postinstall", "prepare", "prepublish"} {
						if _, ok := scripts[key]; ok {
							n.partial = true
						}
					}
				}
				for _, key := range []string{"overrides", "resolutions"} {
					if _, ok := raw[key]; ok {
						n.partial = true
					}
				}
			}
		}
		dir := path.Dir(name)
		_, pnpm := a.files[path.Join(dir, "pnpm-workspace.yaml")]
		_, pnpmLock := a.files[path.Join(dir, "pnpm-lock.yaml")]
		_, yarn := a.files[path.Join(dir, "yarn.lock")]
		_, npm := a.files[path.Join(dir, "package-lock.json")]
		if !npm {
			_, npm = a.files[path.Join(dir, "npm-shrinkwrap.json")]
		}
		count := 0
		for _, yes := range []bool{pnpm || pnpmLock, yarn, npm} {
			if yes {
				count++
			}
		}
		if count > 1 {
			n.partial = true
		}
		if pnpm {
			if n.explicitManager && n.manager != "pnpm" {
				n.partial = true
			}
			n.manager = "pnpm"
			n.workspace = true
			var ws struct {
				Packages []string `yaml:"packages"`
			}
			if err := decodeAdapterYAML(a.files[path.Join(dir, "pnpm-workspace.yaml")].Data, &ws); err != nil {
				n.partial = true
				n.patterns = nil
			} else {
				n.patterns = ws.Packages
				if ws.Packages == nil {
					n.partial = true
				}
			}
		} else if pnpmLock {
			if n.explicitManager && n.manager != "pnpm" {
				n.partial = true
			}
			n.manager = "pnpm"
		} else if yarn && n.manager == "npm" {
			n.manager = "yarn"
		}
		if n.manager == "pnpm" && !pnpm {
			n.workspace = false
			n.patterns = nil
		}
		if n.manager != "npm" && n.manager != "pnpm" && n.manager != "yarn" {
			n.partial = true
			n.manager = "npm"
		}
		packages[name] = n
	}
	plans := []*adapterPlan{}
	claimed := map[string]bool{}
	for _, root := range ids {
		n := packages[root]
		if !n.workspace {
			continue
		}
		p := a.newPlan(n.manager, root)
		a.nodeInputs(p, root, n)
		if _, _, unsupported := a.patterns(n.patterns, "."); unsupported {
			a.partial(p, "unsupported_workspace_pattern")
		}
		if len(n.patterns) > 128 {
			a.partial(p, "workspace_pattern_limit")
			n.patterns = n.patterns[:128]
		}
		for _, candidate := range ids {
			if !a.charge() {
				break
			}
			if candidate == root {
				continue
			}
			rel, ok := relativeUnder(path.Dir(root), path.Dir(candidate))
			if !ok {
				continue
			}
			matched, excluded, unsupported := a.patterns(n.patterns, rel)
			if unsupported {
				a.partial(p, "unsupported_workspace_pattern")
			}
			if excluded {
				a.relation(p, root, candidate, "workspace-excluded")
			}
			if !matched || excluded {
				continue
			}
			p.unit.Members = append(p.unit.Members, candidate)
			claimed[candidate] = true
			a.relation(p, root, candidate, "workspace-member")
			child := packages[candidate]
			a.nodeInputs(p, candidate, child)
			if child.workspace {
				a.partial(p, "nested_workspace_root")
			}
			if child.manager != n.manager && (child.explicitManager || child.manager != "npm") {
				a.partial(p, "conflicting_package_manager")
			}
			for _, lock := range []string{"package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock"} {
				target := path.Join(path.Dir(candidate), lock)
				if _, ok := a.files[target]; ok {
					a.add(p, target, "nested-lock")
					a.partial(p, "nested_lock_ownership")
				}
			}
		}
		plans = append(plans, p)
	}
	for _, name := range ids {
		n := packages[name]
		if n.workspace || claimed[name] {
			continue
		}
		p := a.newPlan(n.manager, name)
		a.nodeInputs(p, name, n)
		plans = append(plans, p)
	}
	// Workspace roots participate in containing-root claims so nested invocation
	// ownership remains explicit rather than silently picking the nearest root.
	return plans
}
func (a *adapterInventory) nodeInputs(p *adapterPlan, name string, n nodePackage) {
	a.nodeLocalInputs(p, name, p.unit.Ecosystem, map[string]bool{}, 0)
	if !n.valid {
		a.partial(p, "unsupported_manifest_syntax")
	}
	if n.partial {
		a.partial(p, "qualified_package_manager_semantics")
	}
	dir := path.Dir(name)
	// Only the invocation root owns a manager lock. Member locks are qualified
	// separately by nodePlans, never silently substituted for that root's lock.
	if name != p.unit.Members[0] {
		return
	}
	switch n.manager {
	case "npm":
		a.optional(p, path.Join(dir, "npm-shrinkwrap.json"), "lockfile")
		if _, ok := a.files[path.Join(dir, "npm-shrinkwrap.json")]; !ok {
			a.optional(p, path.Join(dir, "package-lock.json"), "lockfile")
		}
	case "pnpm":
		a.optional(p, path.Join(dir, "pnpm-lock.yaml"), "lockfile")
		a.optional(p, path.Join(dir, "pnpm-workspace.yaml"), "workspace-config")
	case "yarn":
		a.optional(p, path.Join(dir, "yarn.lock"), "lockfile")
		a.optional(p, path.Join(dir, ".yarnrc.yml"), "manager-config")
	}
	for _, other := range []struct{ manager, base string }{{"npm", "package-lock.json"}, {"npm", "npm-shrinkwrap.json"}, {"pnpm", "pnpm-lock.yaml"}, {"yarn", "yarn.lock"}} {
		if other.manager != n.manager {
			if _, ok := a.files[path.Join(dir, other.base)]; ok {
				a.add(p, path.Join(dir, other.base), "conflicting-lock")
				a.partial(p, "conflicting_package_manager")
			}
		}
	}
	a.optional(p, path.Join(dir, ".npmrc"), "manager-config")
	if config, ok := a.files[path.Join(dir, ".npmrc")]; ok {
		for _, line := range strings.Split(string(config.Data), "\n") {
			key := strings.ToLower(strings.TrimSpace(strings.SplitN(line, "=", 2)[0]))
			switch key {
			case "pnpmfile", "global-pnpmfile", "userconfig", "globalconfig", "workspace-dir":
				a.partial(p, "manager_config_local_reference_unmodeled")
			}
		}
	}
	for _, hook := range []string{".pnpmfile.cjs", "pnpmfile.cjs"} {
		if _, ok := a.files[path.Join(dir, hook)]; ok {
			a.optional(p, path.Join(dir, hook), "manager-hook")
			a.partial(p, "manager_hook_unevaluated")
		}
	}
	if config, ok := a.files[path.Join(dir, ".yarnrc.yml")]; ok {
		var raw map[string]any
		if decodeAdapterYAML(config.Data, &raw) != nil {
			a.partial(p, "unsupported_manager_config")
		} else if _, ok := raw["plugins"]; ok {
			a.partial(p, "manager_plugins_unevaluated")
		}
	}
	for input, roles := range p.inputs {
		if !roles["lockfile"] {
			continue
		}
		f := a.files[input]
		if f.Status != "complete" {
			continue
		}
		switch path.Base(input) {
		case "package-lock.json", "npm-shrinkwrap.json":
			state, _, reason := lockfiles.InspectSyntax(input, f.Data)
			if state != "supported" {
				a.partial(p, reason)
			}
		case "pnpm-lock.yaml":
			var lock map[string]any
			if decodeAdapterYAML(f.Data, &lock) != nil || lock["lockfileVersion"] == nil {
				a.partial(p, "unsupported_lockfile_syntax")
			}
		case "yarn.lock":
			if !bytes.Contains(f.Data, []byte("# yarn lockfile v1")) && !bytes.Contains(f.Data, []byte("__metadata:")) {
				a.partial(p, "unsupported_lockfile_syntax")
			}
		}
	}
}
func stringPatterns(raw any, partial bool) ([]string, bool) {
	patterns := []string{}
	values, ok := raw.([]any)
	if !ok {
		return patterns, true
	}
	for _, v := range values {
		s, ok := v.(string)
		if !ok {
			partial = true
			continue
		}
		patterns = append(patterns, s)
	}
	return patterns, partial
}
func relativeUnder(root, target string) (string, bool) {
	if root == "." {
		return target, true
	}
	if target == root {
		return ".", true
	}
	if strings.HasPrefix(target, root+"/") {
		return strings.TrimPrefix(target, root+"/"), true
	}
	return "", false
}
func (a *adapterInventory) patterns(patterns []string, target string) (matched, excluded, unsupported bool) {
	for _, p := range patterns {
		negative := strings.HasPrefix(p, "!")
		p = strings.TrimPrefix(p, "!")
		p = strings.TrimSuffix(strings.TrimPrefix(p, "./"), "/")
		if p == "" || path.IsAbs(p) || strings.ContainsAny(p, "\\{}[]:") || strings.HasPrefix(p, "../") {
			unsupported = true
			continue
		}
		if a.matchGlob(strings.Split(p, "/"), strings.Split(target, "/")) {
			if negative {
				excluded = true
			} else {
				matched = true
			}
		}
	}
	return
}
func (a *adapterInventory) matchGlob(pattern, target []string) bool {
	if !a.charge() {
		return false
	}
	if len(pattern) == 0 {
		return len(target) == 0
	}
	if pattern[0] == "**" {
		if a.matchGlob(pattern[1:], target) {
			return true
		}
		return len(target) > 0 && a.matchGlob(pattern, target[1:])
	}
	if len(target) == 0 {
		return false
	}
	ok, err := path.Match(pattern[0], target[0])
	return err == nil && ok && a.matchGlob(pattern[1:], target[1:])
}
func decodeAdapterYAML(data []byte, out any) error {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return err
	}
	count := 0
	var check func(*yaml.Node, int) bool
	check = func(n *yaml.Node, depth int) bool {
		count++
		if count > 8192 || depth > 64 || n.Kind == yaml.AliasNode {
			return false
		}
		if n.Kind == yaml.MappingNode {
			keys := map[string]bool{}
			for i := 0; i+1 < len(n.Content); i += 2 {
				key := n.Content[i].Value
				if keys[key] {
					return false
				}
				keys[key] = true
			}
		}
		for _, c := range n.Content {
			if !check(c, depth+1) {
				return false
			}
		}
		return true
	}
	if !check(&root, 0) {
		return errors.New("unsupported YAML structure")
	}
	return root.Decode(out)
}

func (a *adapterInventory) nodeLocalInputs(p *adapterPlan, name, manager string, active map[string]bool, depth int) {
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
	raw, err := declarations.ValidateJSON(a.files[name].Data)
	if err != nil {
		a.partial(p, "unsupported_manifest_syntax")
		return
	}
	for _, section := range []string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies"} {
		deps, ok := raw[section].(map[string]any)
		if !ok {
			continue
		}
		names := []string{}
		for k := range deps {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, dependency := range names {
			version, ok := deps[dependency].(string)
			if !ok {
				a.partial(p, "unsupported_dependency_declaration")
				continue
			}
			prefix := ""
			for _, candidate := range []string{"file:", "link:", "portal:"} {
				if strings.HasPrefix(version, candidate) {
					prefix = candidate
					break
				}
			}
			if prefix == "" {
				continue
			}
			if manager == "npm" && prefix != "file:" || manager == "pnpm" && prefix == "portal:" {
				a.partial(p, "unsupported_manager_local_protocol")
				continue
			}
			target, ok := localTarget(name, strings.TrimPrefix(version, prefix), "package.json")
			if !ok {
				a.external(p, name, "local-package-dependency", "outside_selected_inventory")
				continue
			}
			a.relation(p, name, target, "local-package-dependency")
			a.nodeLocalInputs(p, target, manager, active, depth+1)
		}
	}
}
