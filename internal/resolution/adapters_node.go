package resolution

import (
	"bytes"
	"errors"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"gopkg.in/yaml.v3"
)

type nodePackage struct {
	name, manager, overrides   string
	explicitManager, lifecycle bool
	local                      []string
	workspaceRefs              []string
	patterns                   []string
	workspace, valid, partial  bool
	workspacePartial           bool
	overridden                 []string // Packages named by override fields.
	overridesUnscoped          bool
	unsupportedManager         bool
	severalManagers            bool // The manifest names more than one manager.
	major                      int  // Major version of the manager; 0 when unknown.
	catalogRefs                bool // Versions come from a workspace file.
	unity                      bool // A Unity package, which npm does not install.
	needs                      dependencyFact
}

// override merges settings from the root manifest and a workspace file.
func (n *nodePackage) override(settings map[string]any, evidence string) bool {
	names, present, unscoped := nodeOverrides(settings)
	if present {
		n.overrides = evidence
		n.overridden = unique(append(n.overridden, names...))
		n.overridesUnscoped = n.overridesUnscoped || unscoped || len(n.overridden) == 0 || len(n.overridden) > maxNodeOverridePackages
	}
	return present
}

// unityPackage recognizes the manifest of a Unity package. Unity names its
// oldest supported editor in it, and its own modules start with com.unity.
func unityPackage(raw map[string]any) bool {
	if _, ok := raw["unity"].(string); ok {
		return true
	}
	deps, _ := raw["dependencies"].(map[string]any)
	for name := range deps {
		if strings.HasPrefix(name, "com.unity.") {
			return true
		}
	}
	return false
}

// devEngineManager reads devEngines.packageManager, which Corepack, npm and pnpm
// use when the packageManager field is absent. Corepack ignores other shapes.
func devEngineManager(raw map[string]any) (name, version string, named bool) {
	engines, _ := raw["devEngines"].(map[string]any)
	manager, _ := engines["packageManager"].(map[string]any)
	name, _ = manager["name"].(string)
	version, _ = manager["version"].(string)
	return name, version, name != "" && !strings.Contains(name, "@")
}

var exactMajor = regexp.MustCompile(`^(?:[~^]|>=)?v?([0-9]{1,4})(?:\.[0-9A-Za-z.+-]*)?$`)

// majorVersion returns the major version that a pin or a simple range selects,
// or 0. An open range such as >=9 can select any later one.
func majorVersion(version string) int {
	m := exactMajor.FindStringSubmatch(strings.TrimSpace(version))
	if m == nil {
		return 0
	}
	major, _ := strconv.Atoi(m[1])
	if strings.HasPrefix(strings.TrimSpace(version), ">=") && major < 11 {
		return 0
	}
	return major
}

func parseNodePackage(f AdapterFile) nodePackage {
	n := nodePackage{manager: "npm", valid: f.Status == "complete"}
	if n.valid && path.Base(f.Path) == "pnpm-workspace.yaml" {
		n.needs = dependenciesNone // It selects members and declares nothing.
		return n
	}
	if !n.valid {
		return n
	}
	raw, err := declarations.ValidateJSON(f.Data)
	if err != nil {
		n.valid = false
		return n
	}
	n.name, _ = raw["name"].(string)
	n.unity = unityPackage(raw)
	if field, exists := raw["packageManager"]; exists {
		manager, ok := field.(string)
		name, version, pinned := strings.Cut(manager, "@")
		n.manager, n.explicitManager, n.major = name, true, majorVersion(version)
		if !ok || !pinned || strings.TrimSpace(version) == "" {
			n.partial = true
		}
	}
	if name, version, named := devEngineManager(raw); named && !n.explicitManager {
		n.manager, n.explicitManager, n.major = name, true, majorVersion(version)
	} else if named && name != n.manager {
		n.severalManagers = true
	}
	if ws, ok := raw["workspaces"]; ok {
		n.workspace = true
		if object, ok := ws.(map[string]any); ok {
			if len(object) > 1 {
				n.partial = true
				n.workspacePartial = true
			}
			ws = object["packages"]
		}
		var invalid bool
		n.patterns, invalid = stringPatterns(ws)
		n.workspacePartial = n.workspacePartial || invalid
		n.partial = n.partial || invalid
	}
	if field, exists := raw["scripts"]; exists {
		scripts, ok := field.(map[string]any)
		if !ok {
			n.partial = true
		}
		for _, key := range []string{"preinstall", "install", "postinstall", "prepublish", "preprepare", "prepare", "postprepare"} {
			if script, exists := scripts[key]; exists {
				value, ok := script.(string)
				if !ok {
					n.partial = true
				} else if strings.TrimSpace(value) != "" {
					n.lifecycle = true
					n.partial = true
				}
			}
		}
	}
	pnpm, _ := raw["pnpm"].(map[string]any)
	for _, settings := range []map[string]any{raw, pnpm} {
		if n.override(settings, f.Path) {
			n.partial = true
		}
	}
	for _, section := range []string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies"} {
		field, exists := raw[section]
		if !exists {
			continue
		}
		deps, ok := field.(map[string]any)
		if !ok {
			n.partial = true
			continue
		}
		for id, value := range deps {
			version, ok := value.(string)
			switch {
			case !ok || strings.TrimSpace(version) != version || version == "":
				n.partial = true
			case strings.HasPrefix(version, "file:"), strings.HasPrefix(version, "link:"), strings.HasPrefix(version, "portal:"):
				n.local = append(n.local, version)
			case strings.HasPrefix(version, "workspace:"):
				n.workspaceRefs = append(n.workspaceRefs, id)
			case strings.HasPrefix(version, "catalog:"):
				n.catalogRefs = true
			case strings.HasPrefix(version, "."), strings.HasPrefix(version, "/"), strings.HasPrefix(version, "~/"), strings.HasPrefix(version, "patch:"), strings.Contains(version, "\\"):
				n.partial = true
			}
		}
	}
	n.needs = stringFact(raw, dependenciesUnknown, "dependencies", "devDependencies", "optionalDependencies", "peerDependencies")
	n.local = unique(n.local)
	n.workspaceRefs = unique(n.workspaceRefs)
	return n
}

func (a *adapterInventory) nodePlans() []*adapterPlan {
	packages := map[string]nodePackage{}
	a.node = packages
	ids := []string{}
	for _, name := range a.paths {
		dir := path.Dir(name)
		if path.Base(name) == "pnpm-workspace.yaml" {
			if _, hasManifest := a.files[path.Join(dir, "package.json")]; hasManifest {
				continue
			}
		} else if path.Base(name) != "package.json" {
			continue
		}
		ids = append(ids, name)
		n := parseNodePackage(a.files[name])
		_, pnpm := a.files[path.Join(dir, "pnpm-workspace.yaml")]
		_, pnpmLock := a.files[path.Join(dir, "pnpm-lock.yaml")]
		_, yarn := a.files[path.Join(dir, "yarn.lock")]
		_, bunText := a.files[path.Join(dir, "bun.lock")]
		_, bunBinary := a.files[path.Join(dir, "bun.lockb")]
		bun := bunText || bunBinary
		_, npm := a.files[path.Join(dir, "package-lock.json")]
		if !npm {
			_, npm = a.files[path.Join(dir, "npm-shrinkwrap.json")]
		}
		count := 0
		for _, yes := range []bool{pnpm || pnpmLock, yarn, npm, bun} {
			if yes {
				count++
			}
		}
		if count > 1 {
			n.partial = true
		}
		if pnpm && (!n.explicitManager || n.manager == "pnpm") {
			n.manager = "pnpm"
			n.workspace = true
			var config map[string]any
			err := decodeAdapterYAML(a.files[path.Join(dir, "pnpm-workspace.yaml")].Data, &config)
			patterns, invalid := stringPatterns(config["packages"])
			if err != nil {
				patterns = nil
			}
			n.override(config, path.Join(dir, "pnpm-workspace.yaml"))
			n.patterns = patterns
			n.workspacePartial = n.workspacePartial || err != nil || invalid
			n.partial = n.partial || n.workspacePartial || len(config) > 1
		} else if pnpmLock && !n.explicitManager {
			n.manager = "pnpm"
		} else if bun && !n.explicitManager {
			n.manager = "bun"
		} else if yarn && !n.explicitManager {
			n.manager = "yarn"
		}
		if n.manager == "pnpm" && !pnpm {
			n.workspace = false
			n.patterns = nil
		}
		if n.manager != "npm" && n.manager != "pnpm" && n.manager != "yarn" && n.manager != "bun" {
			n.partial = true
			n.manager = "npm"
			n.unsupportedManager = true
		}
		if n.manager == "bun" {
			n.partial = true
			if n.workspace {
				n.workspacePartial = true
			}
		}
		packages[name] = n
	}
	// Parse each npm configuration once even when many workspace members share it.
	npmrcUnmodeled := map[string]bool{}
	for _, name := range a.paths {
		if path.Base(name) != ".npmrc" {
			continue
		}
		config := a.files[name]
		for _, line := range strings.Split(string(config.Data), "\n") {
			key, _, _ := strings.Cut(line, "=")
			key = strings.ToLower(strings.TrimSpace(key))
			switch key {
			case "pnpmfile", "global-pnpmfile", "userconfig", "globalconfig", "workspace-dir":
				npmrcUnmodeled[name] = true
			}
		}
	}
	plans := []*adapterPlan{}
	claimed := map[string]bool{}
	uncertain := map[string]bool{}
	for _, root := range ids {
		n := packages[root]
		if !n.valid {
			uncertain[path.Dir(root)] = true
		}
		if !n.workspace {
			continue
		}
		p := a.newPlan(n.manager, root)
		a.nodeInputs(p, root, packages, npmrcUnmodeled)
		if n.workspacePartial {
			p.unit.Coverage.LocalMembership = "partial"
		}
		if len(n.patterns) > declarations.MaxPatterns {
			a.partial(p, "workspace_pattern_limit")
			n.patterns = n.patterns[:declarations.MaxPatterns]
			p.unit.Coverage.LocalMembership = "partial"
		}
		if _, _, unsupported := a.patterns(n.patterns, "."); unsupported {
			a.partial(p, "unsupported_workspace_pattern")
			p.unit.Coverage.LocalMembership = "partial"
		}
		for _, candidate := range ids {
			if len(n.patterns) == 0 || !a.charge() {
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
				p.unit.Coverage.LocalMembership = "partial"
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
			if !child.valid || child.workspacePartial {
				p.unit.Coverage.LocalMembership = "partial"
				a.partial(p, "workspace_member_uninspected")
			}
			a.nodeInputs(p, candidate, packages, npmrcUnmodeled)
			if child.workspace {
				a.partial(p, "nested_workspace_root")
			}
			if child.manager != n.manager && (child.explicitManager || child.manager != "npm") {
				a.partial(p, "conflicting_package_manager")
			}
			for _, lock := range []string{"package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb"} {
				target := path.Join(path.Dir(candidate), lock)
				if _, ok := a.files[target]; ok {
					a.add(p, target, "nested-lock")
					a.partial(p, "nested_lock_ownership")
				}
			}
		}
		a.checkNodeWorkspace(p, packages)
		if p.unit.Coverage.LocalMembership == "partial" {
			uncertain[path.Dir(root)] = true
		}
		plans = append(plans, p)
	}
	for _, name := range ids {
		n := packages[name]
		if n.workspace || claimed[name] {
			continue
		}
		p := a.newPlan(n.manager, name)
		a.nodeInputs(p, name, packages, npmrcUnmodeled)
		a.checkNodeWorkspace(p, packages)
		plans = append(plans, p)
	}
	for _, p := range plans {
		a.qualifyUncertainAncestor(p, uncertain)
	}
	// Workspace roots participate in containing-root claims so nested invocation
	// ownership remains explicit rather than silently picking the nearest root.
	return plans
}
func (a *adapterInventory) checkNodeWorkspace(p *adapterPlan, packages map[string]nodePackage) {
	names := map[string]bool{}
	for _, m := range p.unit.Members {
		name := packages[m].name
		if name == "" {
			continue
		}
		if names[name] {
			a.partial(p, "duplicate_workspace_name")
			p.unit.Coverage.LocalMembership = "partial"
		}
		names[name] = true
	}
	for _, m := range p.unit.Members {
		for _, name := range packages[m].workspaceRefs {
			if !a.charge() {
				return
			}
			if !names[name] || p.unit.Ecosystem == "npm" {
				a.partial(p, "workspace_dependency_unresolved")
			}
		}
	}
}

func (a *adapterInventory) nodeInputs(p *adapterPlan, name string, packages map[string]nodePackage, npmrcUnmodeled map[string]bool) {
	n := packages[name]
	a.nodeLocalInputs(p, name, packages, map[string]bool{}, 0)
	dir := path.Dir(name)
	for d := dir; ; d = path.Dir(d) {
		if !a.charge() {
			return
		}
		for _, base := range []string{".npmrc", ".yarnrc", ".yarnrc.yml", "rush.json", "lerna.json", "turbo.json", "nx.json", "project.json", "bun.lock", "bun.lockb", "pnpm-workspace.yaml"} {
			if base == "pnpm-workspace.yaml" && (d != p.unit.Root || p.unit.Ecosystem == "pnpm") {
				continue
			}
			if (base == "bun.lock" || base == "bun.lockb") && d == p.unit.Root && p.unit.Ecosystem == "bun" {
				continue
			}
			if base == ".yarnrc.yml" && d == p.unit.Root && p.unit.Ecosystem == "yarn" {
				continue
			}
			target := path.Join(d, base)
			if _, ok := a.files[target]; ok {
				a.add(p, target, "manager-config")
				if base == "rush.json" || base == "lerna.json" || base == "turbo.json" || base == "nx.json" || base == "project.json" || base == "pnpm-workspace.yaml" {
					p.unit.Coverage.LocalMembership = "partial"
				}
				if base != ".npmrc" || npmrcUnmodeled[target] {
					a.partial(p, "unmodeled_manager_input")
				}
			}
		}
		if d == "." {
			break
		}
	}
	// Only the invocation root owns a manager lock. Member locks are qualified
	// separately by nodePlans, never silently substituted for that root's lock.
	if name != p.unit.Members[0] {
		return
	}
	switch n.manager {
	case "bun":
		a.optional(p, path.Join(dir, "bunfig.toml"), "manager-config")
		a.optional(p, path.Join(dir, "bun.lock"), "lockfile")
		a.optional(p, path.Join(dir, "bun.lockb"), "lockfile")
		a.partial(p, "bun_lock_semantics_unmodeled")
		if _, x := a.files[path.Join(dir, "bun.lock")]; x {
			if _, y := a.files[path.Join(dir, "bun.lockb")]; y {
				a.partial(p, "conflicting_bun_lockfiles")
			}
		}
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
	for _, other := range []struct{ manager, base string }{{"npm", "package-lock.json"}, {"npm", "npm-shrinkwrap.json"}, {"pnpm", "pnpm-lock.yaml"}, {"yarn", "yarn.lock"}, {"bun", "bun.lock"}, {"bun", "bun.lockb"}} {
		if other.manager != n.manager {
			if _, ok := a.files[path.Join(dir, other.base)]; ok {
				a.add(p, path.Join(dir, other.base), "conflicting-lock")
				a.partial(p, "conflicting_package_manager")
			}
		}
	}
	for _, hook := range []string{".pnpmfile.cjs", "pnpmfile.cjs"} {
		if _, ok := a.files[path.Join(dir, hook)]; ok {
			a.optional(p, path.Join(dir, hook), "manager-hook")
			a.partial(p, "manager_hook_unevaluated")
		}
	}
	if config, ok := a.files[path.Join(dir, ".yarnrc.yml")]; ok && n.manager == "yarn" {
		var raw map[string]any
		if decodeAdapterYAML(config.Data, &raw) != nil {
			a.partial(p, "unsupported_manager_config")
		} else {
			// Yarn configuration can select local executables, environment files,
			// patches, and other inputs. Until its fields are modeled, retaining
			// only the config file does not establish a complete input set.
			if len(raw) > 0 {
				a.partial(p, "unsupported_manager_config")
			}
			if _, ok := raw["plugins"]; ok {
				a.partial(p, "manager_plugins_unevaluated")
			}
		}
	}
	for input, roles := range p.inputs {
		if reason := a.files[input].lockReason; roles["lockfile"] && reason != "" {
			a.partial(p, reason)
		}
	}
}
func stringPatterns(raw any) ([]string, bool) {
	partial := false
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
func yarnLockHeader(data []byte) bool {
	for line := range bytes.Lines(data) {
		line = bytes.TrimSpace(line)
		if bytes.Equal(line, []byte("# yarn lockfile v1")) {
			return true
		}
		if len(line) != 0 && line[0] != '#' {
			return bytes.Equal(line, []byte("__metadata:"))
		}
	}
	return false
}

func (a *adapterInventory) patterns(patterns []string, target string) (matched, excluded, unsupported bool) {
	for _, p := range patterns {
		if !a.charge() {
			return false, false, true
		}
		p, negative := strings.CutPrefix(p, "!")
		ok, err := declarations.MatchPattern(p, target)
		if err != nil || strings.ContainsAny(p, "[]:") {
			unsupported = true
			continue
		}
		if ok {
			if negative {
				excluded = true
			} else {
				matched = true
			}
		}
	}
	return
}
func decodeAdapterYAML(data []byte, out any) error {
	root, err := parseBoundedYAML(data, 8192)
	if err != nil {
		return err
	}
	return root.Decode(out)
}

func parseBoundedYAML(data []byte, maxNodes int) (*yaml.Node, error) {
	return parseBoundedYAMLKind(data, maxNodes, yaml.MappingNode)
}

func parseBoundedYAMLKind(data []byte, maxNodes int, kind yaml.Kind) (*yaml.Node, error) {
	var root yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&root); err != nil {
		return nil, err
	}
	if len(root.Content) != 1 || root.Content[0].Kind != kind || decoder.Decode(new(yaml.Node)) != io.EOF {
		return nil, errors.New("expected one YAML document of the requested kind")
	}
	count := 0
	var check func(*yaml.Node, int) bool
	check = func(n *yaml.Node, depth int) bool {
		count++
		if count > maxNodes || depth > 64 || n.Kind == yaml.AliasNode {
			return false
		}
		// The parser already resolved implicit scalars. Explicit tags can
		// still fail conversion (for example !!int or !!binary).
		if n.Kind == yaml.ScalarNode && n.Style&yaml.TaggedStyle != 0 {
			var value any
			if n.Decode(&value) != nil {
				return false
			}
		}
		if n.Kind == yaml.MappingNode {
			keys := make(map[string]bool, min(len(n.Content)/2, maxNodes-count))
			for i := 0; i+1 < len(n.Content); i += 2 {
				key := n.Content[i].Value
				if n.Content[i].Kind != yaml.ScalarNode || n.Content[i].Tag == "!!merge" || keys[key] {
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
		return nil, errors.New("unsupported YAML structure")
	}
	return root.Content[0], nil
}

func (a *adapterInventory) nodeLocalInputs(p *adapterPlan, name string, packages map[string]nodePackage, active map[string]bool, depth int) {
	if depth > 64 {
		a.partial(p, "input_depth_limit")
		return
	}
	if active[name] {
		a.partial(p, "input_cycle")
		return
	}
	role := "manifest"
	if path.Base(name) == "pnpm-workspace.yaml" {
		role = "workspace-config"
	}
	if !a.add(p, name, role) || p.visited[name] {
		return
	}
	p.visited[name] = true
	n := packages[name]
	if !n.valid {
		a.partial(p, "unsupported_manifest_syntax")
		p.unit.Coverage.LocalMembership = "partial"
		return
	}
	if n.partial {
		a.partial(p, "qualified_package_manager_semantics")
	}
	if n.overrides != "" {
		if n.overridesUnscoped {
			a.versionCondition(p, n.overrides, "node_overrides_unevaluated")
		} else {
			a.packageConditions(p, n.overrides, "node_overrides_unevaluated", n.overridden)
		}
	}
	if n.lifecycle && a.retain(len(name)+len("npm_lifecycle_script")+96) {
		p.unit.Conditions = append(p.unit.Conditions, condition(name, "npm_lifecycle_script"))
	}
	if len(n.local) == 0 {
		return
	}
	active[name] = true
	defer delete(active, name)
	for _, version := range n.local {
		if !a.charge() {
			return
		}
		protocol, raw, _ := strings.Cut(version, ":")
		if p.unit.Ecosystem == "npm" && protocol != "file" || p.unit.Ecosystem == "pnpm" && protocol == "portal" {
			a.partial(p, "unsupported_manager_local_protocol")
			continue
		}
		target, ok := localTarget(name, raw, "package.json")
		if !ok || declarations.InstalledNPM(target) {
			a.external(p, name, "local-package-dependency", "outside_selected_inventory")
			continue
		}
		a.relation(p, name, target, "local-package-dependency")
		a.nodeLocalInputs(p, target, packages, active, depth+1)
	}
}
