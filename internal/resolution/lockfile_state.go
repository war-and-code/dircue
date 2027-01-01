package resolution

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/ecosystems"
	"github.com/war-and-code/dircue/v2/internal/gradlelexer"
	"github.com/war-and-code/dircue/v2/internal/lockfiles"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

const (
	lockObserved      = "observed"
	lockMissing       = "missing"
	lockIndeterminate = "indeterminate"
	lockNotApplicable = "not_applicable"
	unknownManager    = "unknown"
	// A Gradle or pnpm build can expect one lockfile for each member.
	maxExpectedLocks = 64
)

// lockSlot is one place where the package manager would write a lockfile.
type lockSlot struct {
	expected []string
	observed []string
	needs    dependencyFact
}

// lockEvidence collects what one unit shows. Doubts are reasons that the
// lockfile could exist somewhere else. Each one rules out "missing". Notes
// explain an absent lockfile without changing the state.
type lockEvidence struct {
	manager string
	support ecosystems.Support
	slots   []lockSlot
	doubts  []string
	notes   []string
}

func (e *lockEvidence) doubt(reason string) { e.doubts = append(e.doubts, reason) }
func (e *lockEvidence) note(reason string)  { e.notes = append(e.notes, reason) }

// observation reduces the evidence to one state. "missing" needs a supported
// lockfile, a declared dependency and no doubt about the location.
func (e *lockEvidence) observation() *mapdoc.ResolutionLockfile {
	o := &mapdoc.ResolutionLockfile{Manager: e.manager, Support: string(e.support), State: lockNotApplicable, ExpectedPaths: []string{}, Paths: []string{}, Reasons: []string{}}
	if e.support == ecosystems.None {
		o.Reasons = unique(append([]string{"lockfile_not_supported"}, e.notes...))
		return o
	}
	// Name the places that certainly need a lockfile. Without any, name the
	// places that might.
	var declared, possible []string
	needs := dependenciesNone
	for _, s := range e.slots {
		needs = widen(needs, s.needs)
		o.Paths = append(o.Paths, s.observed...)
		switch {
		case len(s.observed) > 0:
		case s.needs == dependenciesDeclared:
			declared = append(declared, s.expected...)
		case s.needs == dependenciesUnknown:
			possible = append(possible, s.expected...)
		}
	}
	o.Paths = unique(o.Paths)
	o.ExpectedPaths = append(o.ExpectedPaths, declared...)
	if needs != dependenciesDeclared {
		o.ExpectedPaths = append(o.ExpectedPaths, possible...)
	}
	switch {
	case len(o.Paths) > 0:
		o.State = lockObserved
		o.ExpectedPaths = append([]string{}, declared...)
		if len(declared) > 0 {
			o.Reasons = append(o.Reasons, "members_without_lockfile")
			o.Reasons = append(o.Reasons, e.doubts...)
		}
	case needs == dependenciesNone:
		o.ExpectedPaths = []string{}
		o.Reasons = append(o.Reasons, "no_declared_dependencies")
	case len(e.doubts) > 0 || needs == dependenciesUnknown || e.support == ecosystems.Unknown || len(o.ExpectedPaths) == 0:
		o.State = lockIndeterminate
		o.Reasons = append(o.Reasons, e.doubts...)
		if needs == dependenciesUnknown {
			o.Reasons = append(o.Reasons, "dependencies_unknown")
		}
		if e.support == ecosystems.Unknown {
			o.Reasons = append(o.Reasons, "package_manager_unknown")
		}
	default:
		o.State = lockMissing
	}
	if o.State == lockMissing || o.State == lockIndeterminate {
		o.Reasons = append(o.Reasons, e.notes...)
	}
	o.ExpectedPaths = unique(o.ExpectedPaths)
	if len(o.ExpectedPaths) > maxExpectedLocks {
		o.ExpectedPaths = o.ExpectedPaths[:maxExpectedLocks]
		o.Reasons = append(o.Reasons, "expected_paths_truncated")
	}
	o.Reasons = unique(o.Reasons)
	return o
}

// qualifyLockfile withdraws answers that depend on having seen every file. An
// observed lockfile stays observed.
func qualifyLockfile(u *Unit, reason string) {
	l := u.Lockfile
	if l == nil || l.Support == string(ecosystems.None) {
		return
	}
	if l.State != lockObserved {
		l.State = lockIndeterminate
		l.Reasons = slices.DeleteFunc(l.Reasons, func(r string) bool { return r == "no_declared_dependencies" })
	}
	l.Reasons = unique(append(l.Reasons, reason))
}

// QualifyLockfiles withdraws every answer that depends on files outside the
// selected source.
func QualifyLockfiles(r *Fragment, reason string) {
	if r == nil {
		return
	}
	for i := range r.Units {
		qualifyLockfile(&r.Units[i], reason)
	}
}

// questionMissing withdraws a missing lockfile next to a file that is named like
// one but matches no rule. Plugins such as gradle-consistent-versions write
// their own lockfile in place of the one that the build tool supports.
func questionMissing(r *Fragment) {
	const reason = "unrecognized_lockfile_name"
	dirs := map[string]bool{}
	for _, u := range r.Unassigned {
		if u.Reason == reason {
			dirs[path.Dir(u.Path)] = true
		}
	}
	if len(dirs) == 0 {
		return
	}
	for i := range r.Units {
		u := &r.Units[i]
		if l := u.Lockfile; l != nil && l.State == lockMissing && (dirs[u.Root] || slices.ContainsFunc(l.ExpectedPaths, func(p string) bool { return dirs[path.Dir(p)] })) {
			qualifyLockfile(u, reason)
		}
	}
}

// observeLockfile runs after ownership is settled and before the unit is
// finished, while the selected bytes are still available.
func (a *adapterInventory) observeLockfile(p *adapterPlan) {
	var e lockEvidence
	switch p.unit.Ecosystem {
	case "flyway", "liquibase":
		return // Migration scripts are not packages.
	case "npm", "yarn", "pnpm", "bun":
		e = a.nodeLock(p)
	case "cargo":
		e = a.cargoLock(p)
	case "composer":
		e = a.composerLock(p)
	case "python":
		e = a.pythonLock(p)
	case "ruby":
		e = a.rubyLock(p)
	case "pub":
		e = a.pubLock(p)
	case "swift":
		e = a.swiftLock(p)
	case "mix":
		e = a.mixLock(p)
	case "terraform":
		e = a.terraformLock(p)
	case "helm":
		e = a.helmLock(p)
	case "dbt":
		e = a.dbtLock(p)
	case "nuget":
		e = a.nugetLock(p)
	default:
		m := ecosystems.ByID(p.unit.Ecosystem)
		if m == nil {
			return
		}
		e = lockEvidence{manager: m.ID, support: m.Support}
		if m.Support != ecosystems.None {
			e = a.catalogLock(p, m)
		}
	}
	for _, reason := range []string{"ancestor_workspace_uninspected", "competing_roots"} {
		if slices.Contains(p.unit.ReasonCodes, reason) {
			e.doubt(reason)
		}
	}
	if vendored(p.unit.Root) {
		e.doubt("vendored_source")
	}
	// Another file group can hold the expected lockfile. If that group is
	// incomplete, its absence proves nothing.
	for _, s := range e.slots {
		for _, name := range s.expected {
			if _, omitted := a.limits.Omitted[AdapterGroup(name)]; omitted {
				e.doubt("inventory_incomplete")
			}
		}
	}
	o := e.observation()
	if !a.lockfileAllowed(o) {
		o = &mapdoc.ResolutionLockfile{Manager: e.manager, Support: string(e.support), State: lockIndeterminate, ExpectedPaths: []string{}, Paths: []string{}, Reasons: []string{"adapter_limit"}}
		if e.support == ecosystems.None {
			o.State = lockNotApplicable
		}
	}
	p.unit.Lockfile = o
}

// vendored reports whether a project sits below a directory that holds copies
// of other projects. Those copies follow the lockfile of their consumer.
func vendored(dir string) bool {
	for _, segment := range strings.Split(dir, "/") {
		switch segment {
		case "vendor", "third_party", "third-party", "node_modules", "bower_components", "Pods", "Carthage", ".terraform", ".terragrunt-cache":
			return true
		}
	}
	return false
}

// slot describes a lockfile beside one manifest directory. Only files that the
// unit already owns count as observed.
func (p *adapterPlan) slot(dir string, needs dependencyFact, expected string, others ...string) lockSlot {
	s := lockSlot{needs: needs, expected: []string{path.Join(dir, expected)}}
	for _, name := range append([]string{expected}, others...) {
		if target := path.Join(dir, name); p.inputs[target] != nil {
			s.observed = append(s.observed, target)
		}
	}
	return s
}

var nodeLocks = map[string][]string{
	"npm": {"package-lock.json", "npm-shrinkwrap.json"}, "yarn": {"yarn.lock"}, "pnpm": {"pnpm-lock.yaml"}, "bun": {"bun.lock", "bun.lockb"},
}

func (a *adapterInventory) nodeLock(p *adapterPlan) lockEvidence {
	manager, root := p.unit.Ecosystem, p.unit.Root
	e := lockEvidence{manager: manager, support: ecosystems.Default}
	pkg := a.node[p.root()]
	needs := dependenciesNone
	for _, m := range p.unit.Members {
		needs = widen(needs, a.node[m].needs)
	}
	if lock, listed := a.rushLock(root); listed {
		e.manager = "rush"
		slot := lockSlot{needs: needs, expected: []string{lock.path}}
		if a.adopt(p, lock.path, "lockfile") {
			slot.observed = slot.expected
		}
		if lock.guess {
			e.doubt("rush_configuration_unresolved")
		}
		e.slots = []lockSlot{slot}
		return e
	}
	if pkg.unsupportedManager {
		e.manager, e.support = unknownManager, ecosystems.Unknown
		e.slots = []lockSlot{{needs: needs}}
		return e
	}
	if manager == "npm" && !pkg.explicitManager && !a.has(path.Join(root, "package-lock.json")) && !a.has(path.Join(root, "npm-shrinkwrap.json")) {
		// Nothing in the project names a manager. An enclosing project is
		// the best evidence.
		e.note("package_manager_assumed")
		manager = a.nodeManagerAbove(root)
		e.manager = manager
	}
	names := nodeLocks[manager]
	e.slots = []lockSlot{p.slot(root, needs, names[0], names[1:]...)}
	if a.angularProject(root) {
		// The workspace root installs its libraries. Their own manifests only
		// describe what gets published.
		e.doubt("possible_owner_elsewhere")
	}
	if pkg.unity {
		// The project that uses the package holds packages-lock.json.
		e.doubt("possible_owner_elsewhere")
	}
	split := a.nodeLockSettings(p, &e, pkg)
	if !pkg.workspace && (len(pkg.workspaceRefs) > 0 || pkg.catalogRefs) {
		e.doubt("workspace_root_unobserved")
	}
	for _, roles := range p.inputs {
		if roles["nested-lock"] && !split {
			e.doubt("nested_lockfiles")
		}
		if roles["conflicting-lock"] {
			e.doubt("other_manager_lockfile")
		}
	}
	// These tools can link projects without a workspace field.
	if a.above("monorepo", root, func(dir string) bool {
		return slices.ContainsFunc([]string{"rush.json", "lerna.json", "turbo.json", "nx.json"}, func(base string) bool { return a.has(path.Join(dir, base)) })
	}) {
		e.doubt("monorepo_tool_unevaluated")
	}
	return e
}

// nodeManagerAbove returns the manager of the nearest enclosing project.
func (a *adapterInventory) nodeManagerAbove(dir string) string {
	for dir != "." {
		dir = path.Dir(dir)
		if a.lockWork--; a.lockWork < 0 {
			break
		}
		if n, ok := a.node[path.Join(dir, "package.json")]; ok && !n.unsupportedManager {
			return n.manager
		}
	}
	return "npm"
}

// yarnLockOff matches the classic options that stop Yarn from writing a
// lockfile. Classic Yarn has no option that moves it.
var yarnLockOff = regexp.MustCompile(`(?m)^[ \t]*"?--([a-z]+\.)?(no|pure)-lockfile"?([ \t]+"?true"?)?[ \t\r]*$`)

// nodeLockSettings applies committed settings that turn a lockfile off, rename
// it or split it across workspace members. It reports a split.
func (a *adapterInventory) nodeLockSettings(p *adapterPlan, e *lockEvidence, pkg nodePackage) bool {
	root := p.unit.Root
	npmrc, _ := a.text(path.Join(root, ".npmrc"))
	switch p.unit.Ecosystem {
	case "npm":
		if v, ok := iniSetting([]byte(npmrc), "packagelock"); ok && v == "false" {
			e.note("disabled_by_setting")
		}
	case "yarn":
		if text, ok := a.text(path.Join(root, ".yarnrc.yml")); ok && strings.Contains(text, "lockfileFilename") {
			e.doubt("lockfile_location_configured")
		}
		if text, ok := a.text(path.Join(root, ".yarnrc")); ok && yarnLockOff.MatchString(text) {
			e.note("disabled_by_setting")
		}
	case "pnpm":
		workspace, readable := a.yamlMapping(path.Join(root, "pnpm-workspace.yaml"))
		if !readable {
			e.doubt("lockfile_location_configured")
		}
		setting := func(key string) string {
			if v, ok := yamlSetting(workspace, key); ok {
				return v
			}
			v, _ := iniSetting([]byte(npmrc), key)
			return v
		}
		if setting("lockfile") == "false" {
			e.note("disabled_by_setting")
		}
		if setting("lockfiledir") != "" || setting("gitbranchlockfile") == "true" {
			e.doubt("lockfile_location_configured")
		}
		if setting("sharedworkspacelockfile") == "false" && pkg.workspace {
			e.slots = nil
			for _, m := range p.unit.Members {
				e.slots = append(e.slots, p.slot(path.Dir(m), a.node[m].needs, "pnpm-lock.yaml"))
			}
			return true
		}
	}
	return false
}

// rushConfig maps each project directory in rush.json to the lockfile that it
// shares. Rush keeps lockfiles below common/config, never beside a project.
type rushConfig map[string]rushLockfile

type rushLockfile struct {
	path string
	// guess means that rush.json does not name one supported manager.
	guess bool
}

// angularProject reports whether the nearest enclosing angular.json lists root
// as one of its projects. It assumes so when that file cannot be read.
func (a *adapterInventory) angularProject(root string) bool {
	for dir := root; dir != "."; {
		dir = path.Dir(dir)
		if a.lockWork--; a.lockWork < 0 {
			break
		}
		name := path.Join(dir, "angular.json")
		if !a.has(name) {
			continue
		}
		roots, known := a.angular[name]
		if !known {
			roots = a.readAngular(name)
			if a.angular == nil {
				a.angular = map[string]map[string]bool{}
			}
			a.angular[name] = roots
		}
		return roots == nil || roots[root]
	}
	return false
}

func (a *adapterInventory) readAngular(name string) map[string]bool {
	doc, err := declarations.ValidateJSONC(a.files[name].Data)
	if err != nil {
		return nil
	}
	roots := map[string]bool{}
	projects, _ := doc["projects"].(map[string]any)
	for _, item := range projects {
		if a.lockWork--; a.lockWork < 0 {
			return nil
		}
		project, _ := item.(map[string]any)
		if root, ok := project["root"].(string); ok {
			roots[path.Join(path.Dir(name), root)] = true
		}
	}
	return roots
}

// rushLock finds the shared lockfile when an enclosing rush.json lists a
// project.
func (a *adapterInventory) rushLock(root string) (rushLockfile, bool) {
	for dir := root; dir != "."; {
		dir = path.Dir(dir)
		if a.lockWork--; a.lockWork < 0 {
			break
		}
		name := path.Join(dir, "rush.json")
		if !a.has(name) {
			continue
		}
		config, known := a.rush[name]
		if !known {
			config = a.readRush(name)
			if a.rush == nil {
				a.rush = map[string]rushConfig{}
			}
			a.rush[name] = config
		}
		lock, listed := config[root]
		return lock, listed
	}
	return rushLockfile{}, false
}

func (a *adapterInventory) readRush(name string) rushConfig {
	config, dir := rushConfig{}, path.Dir(name)
	doc, err := declarations.ValidateJSONC(a.files[name].Data)
	if err != nil {
		return config
	}
	shared := rushLockfile{guess: true}
	for field, base := range map[string]string{"pnpmVersion": "pnpm-lock.yaml", "yarnVersion": "yarn.lock", "npmVersion": "npm-shrinkwrap.json"} {
		if doc[field] == nil {
			continue
		}
		shared = rushLockfile{path: path.Join(dir, "common/config/rush", base), guess: shared.path != ""}
	}
	if shared.path == "" {
		shared.path = path.Join(dir, "common/config/rush/pnpm-lock.yaml")
	}
	projects, _ := doc["projects"].([]any)
	for _, item := range projects {
		if a.lockWork--; a.lockWork < 0 {
			break
		}
		project, _ := item.(map[string]any)
		folder, _ := project["projectFolder"].(string)
		root := path.Join(dir, folder)
		if folder == "" || !ValidPath(root) {
			continue
		}
		lock := shared
		// A subspace keeps its own lockfile in another directory.
		space, named := project["subspaceName"].(string)
		if !named {
			space = "default"
		}
		subspace := path.Join(dir, "common/config/subspaces", space, "pnpm-lock.yaml")
		if (named || a.has(subspace)) && ValidPath(subspace) {
			lock.path = subspace
		}
		config[root] = lock
	}
	return config
}

func (a *adapterInventory) cargoLock(p *adapterPlan) lockEvidence {
	e := lockEvidence{manager: "cargo", support: ecosystems.Default}
	needs := dependenciesNone
	for _, m := range p.unit.Members {
		fact := dependenciesUnknown
		if f := a.files[m]; f.Status == "complete" {
			if doc, err := declarations.ValidateTOML(f.Data); err == nil {
				if m == p.root() && doc["workspace"] == nil && cargoInherits(doc) {
					e.doubt("workspace_root_unobserved")
				}
				fact = keyFact(doc, "dependencies", "dev-dependencies", "dev_dependencies", "build-dependencies", "build_dependencies",
					"target.*.dependencies", "target.*.dev-dependencies", "target.*.build-dependencies")
			}
		}
		needs = widen(needs, fact)
	}
	e.slots = []lockSlot{p.slot(p.unit.Root, needs, "Cargo.lock")}
	for name, roles := range p.inputs {
		if !roles["cargo-config"] {
			continue
		}
		doc, err := declarations.ValidateTOML(a.files[name].Data)
		if resolver, _ := doc["resolver"].(map[string]any); err != nil || resolver["lockfile-path"] != nil {
			e.doubt("lockfile_location_configured")
		}
	}
	if slices.Contains(p.unit.ReasonCodes, "workspace_root_uninspected") {
		e.doubt("ancestor_workspace_uninspected")
	}
	return e
}

// cargoInherits reports whether a manifest takes values from a workspace root.
func cargoInherits(doc map[string]any) bool {
	inherited := func(entries map[string]any) bool {
		for _, entry := range entries {
			if table, _ := entry.(map[string]any); table["workspace"] == true {
				return true
			}
		}
		return false
	}
	pkg, _ := doc["package"].(map[string]any)
	if pkg["workspace"] != nil || inherited(pkg) {
		return true
	}
	for _, section := range []string{"dependencies", "dev-dependencies", "build-dependencies"} {
		if deps, _ := doc[section].(map[string]any); inherited(deps) {
			return true
		}
	}
	lints, _ := doc["lints"].(map[string]any)
	return lints["workspace"] == true
}

var composerPlatform = regexp.MustCompile(`^(php(-64bit|-ipv6|-zts|-debug)?|hhvm|composer(-plugin-api|-runtime-api)?|(ext|lib)-.+)$`)

func (a *adapterInventory) composerLock(p *adapterPlan) lockEvidence {
	e := lockEvidence{manager: "composer", support: ecosystems.Default}
	needs := dependenciesUnknown
	if f := a.files[p.root()]; f.Status == "complete" {
		if doc, err := declarations.ValidateJSON(f.Data); err == nil {
			needs = keyFact(without(doc, "require", composerPlatform.MatchString), "require")
			needs = widen(needs, keyFact(without(doc, "require-dev", composerPlatform.MatchString), "require-dev"))
			if config, _ := doc["config"].(map[string]any); config["lock"] == false {
				e.note("disabled_by_setting")
			}
		}
	}
	e.slots = []lockSlot{p.slot(p.unit.Root, needs, "composer.lock")}
	return e
}

func isPythonItself(name string) bool { return strings.EqualFold(name, "python") }

// pythonDependencies reads the declaration tables of the common tools. The
// build-system table is left out because no lockfile covers it.
func pythonDependencies(doc map[string]any) dependencyFact {
	fact := keyFact(doc, "project.dependencies", "project.optional-dependencies.*", "dependency-groups.*",
		"tool.uv.dev-dependencies", "tool.pdm.dev-dependencies.*", "tool.poetry.dev-dependencies", "tool.poetry.group.*.dependencies",
		"tool.rye.dev-dependencies", "tool.pixi.dependencies", "tool.pixi.pypi-dependencies", "tool.pixi.feature.*.dependencies", "tool.pixi.feature.*.pypi-dependencies")
	tool, _ := doc["tool"].(map[string]any)
	if poetry, ok := tool["poetry"].(map[string]any); ok {
		fact = widen(fact, keyFact(without(poetry, "dependencies", isPythonItself), "dependencies"))
	}
	if project, ok := doc["project"].(map[string]any); ok && fact == dependenciesNone {
		dynamic, _ := project["dynamic"].([]any)
		for _, field := range dynamic {
			if field == "dependencies" || field == "optional-dependencies" {
				return dependenciesUnknown
			}
		}
	}
	return fact
}

var pythonTools = []struct{ id, lock string }{{"uv", "uv.lock"}, {"poetry", "poetry.lock"}, {"pdm", "pdm.lock"}, {"pixi", "pixi.lock"}, {"rye", "requirements.lock"}}

func (a *adapterInventory) pythonLock(p *adapterPlan) lockEvidence {
	name, root := p.root(), p.unit.Root
	switch base := path.Base(name); base {
	case "Pipfile":
		e := lockEvidence{manager: "pipenv", support: ecosystems.Default}
		e.slots = []lockSlot{p.slot(root, a.pipfileFact(name), "Pipfile.lock")}
		return e
	case "pyproject.toml", "setup.py", "setup.cfg":
	default:
		return lockEvidence{manager: "pip", support: ecosystems.None}
	}
	var tool map[string]any
	needs := dependenciesNone
	for _, m := range p.unit.Members {
		fact := dependenciesUnknown
		if text, ok := a.text(m); ok && path.Base(m) == "pyproject.toml" {
			if doc, err := declarations.ValidateTOML([]byte(text)); err == nil {
				fact = pythonDependencies(doc)
				if fact == dependenciesNone && (a.has(path.Join(path.Dir(m), "setup.py")) || a.has(path.Join(path.Dir(m), "setup.cfg"))) {
					fact = dependenciesUnknown
				}
				if m == name {
					tool, _ = doc["tool"].(map[string]any)
				}
			}
		}
		needs = widen(needs, fact)
	}
	configured, locked := map[string]bool{}, map[string]bool{}
	for _, t := range pythonTools {
		_, configured[t.id] = tool[t.id].(map[string]any)
	}
	if a.has(path.Join(root, "uv.toml")) {
		configured["uv"] = true
	}
	if uv, _ := tool["uv"].(map[string]any); uv["managed"] == false {
		configured["uv"] = false
	}
	// Pixi reads pixi.toml in preference to pyproject.toml.
	if _, separate := a.shared[path.Join(root, "pixi.toml")]; separate {
		configured["pixi"] = false
	} else if a.adopt(p, path.Join(root, "pixi.lock"), "environment-input") {
		a.partial(p, "unsupported_python_lockfile")
	}
	for _, base := range []string{"requirements.lock", "requirements-dev.lock"} {
		if a.has(path.Join(root, base)) {
			a.add(p, path.Join(root, base), "environment-input")
			a.partial(p, "unsupported_python_lockfile")
		}
	}
	var standard []string
	for target := range p.inputs {
		if path.Dir(target) != root {
			continue
		}
		if resolutionrules.Pylock(path.Base(target)) {
			standard = append(standard, target)
		}
		for _, t := range pythonTools {
			locked[t.id] = locked[t.id] || path.Base(target) == t.lock
		}
	}
	owner, several := pythonOwner(configured, locked)
	e := lockEvidence{manager: owner, support: ecosystems.Default}
	slot := lockSlot{needs: needs, observed: standard}
	for _, t := range pythonTools {
		target := path.Join(root, t.lock)
		switch {
		case owner == t.id:
			slot.expected = []string{target}
			if locked[t.id] {
				slot.observed = append(slot.observed, target)
			}
		case locked[t.id] && owner == unknownManager:
			slot.observed = append(slot.observed, target)
		case locked[t.id]:
			e.doubt("other_manager_lockfile")
		case owner == unknownManager && t.id != "pixi" && t.id != "rye":
			slot.expected = append(slot.expected, target)
		}
	}
	if owner == unknownManager {
		e.support = ecosystems.Unknown
		slot.expected = append(slot.expected, path.Join(root, "pylock.toml"))
		if several {
			e.doubt("several_package_managers")
		}
	}
	if pdm, _ := tool["pdm"].(map[string]any); owner == "pdm" {
		if lock, _ := pdm["lock"].(map[string]any); lock["format"] == "pylock" {
			slot.expected = []string{path.Join(root, "pylock.toml")}
		}
	}
	uv, _ := tool["uv"].(map[string]any)
	if sources, _ := uv["sources"].(map[string]any); uv["workspace"] == nil {
		for _, value := range sources {
			if table, _ := value.(map[string]any); table["workspace"] == true {
				e.doubt("workspace_root_unobserved")
			}
		}
	}
	e.slots = []lockSlot{slot}
	return e
}

// pythonOwner names the tool that writes the lockfile. Configuration counts
// before an existing lockfile, which can be left over from another tool.
func pythonOwner(configured, locked map[string]bool) (owner string, several bool) {
	pick := func(accept func(string) bool) (string, int) {
		found, count := unknownManager, 0
		for _, t := range pythonTools {
			if accept(t.id) {
				found, count = t.id, count+1
			}
		}
		if count != 1 {
			found = unknownManager
		}
		return found, count
	}
	owner, tools := pick(func(id string) bool { return configured[id] })
	if tools == 1 {
		return owner, false
	}
	if tools > 1 {
		owner, _ = pick(func(id string) bool { return configured[id] && locked[id] })
		return owner, owner == unknownManager
	}
	owner, locks := pick(func(id string) bool { return locked[id] })
	return owner, locks > 1
}

func (a *adapterInventory) pipfileFact(name string) dependencyFact {
	text, ok := a.text(name)
	doc, err := declarations.ValidateTOML([]byte(text))
	if !ok || err != nil {
		return dependenciesUnknown
	}
	fact := keyFact(doc, "packages", "dev-packages")
	for table := range doc {
		switch table {
		case "source", "packages", "dev-packages", "requires", "scripts", "pipenv", "pipfile":
		default:
			// Any other table is a custom package category.
			fact = widen(fact, dependenciesUnknown)
		}
	}
	return fact
}

var (
	rubyGem        = regexp.MustCompile(`^\s*(gem\s*\(?\s*["']|gemspec\b)`)
	bundlerLockDSL = regexp.MustCompile(`(?m)^\s*lockfile\b`)
	bundlerNoLock  = regexp.MustCompile(`(?m)^\s*lockfile\s*\(?\s*false\b`)
)

func (a *adapterInventory) rubyLock(p *adapterPlan) lockEvidence {
	name := p.root()
	if path.Ext(name) == ".gemspec" {
		return lockEvidence{manager: "rubygems", support: ecosystems.None}
	}
	e := lockEvidence{manager: "bundler", support: ecosystems.Default}
	text, ok := a.text(name)
	needs := dependenciesUnknown
	if ok {
		needs = programFact([]byte(text), rubyGem, "#", []string{"=begin", "<<"})
	}
	lock := "Gemfile.lock"
	if path.Base(name) == "gems.rb" {
		lock = "gems.locked"
	}
	e.slots = []lockSlot{p.slot(p.unit.Root, needs, lock)}
	if bundlerNoLock.MatchString(text) {
		e.note("disabled_by_setting")
	} else if bundlerLockDSL.MatchString(text) {
		e.doubt("lockfile_location_configured")
	}
	return e
}

func (a *adapterInventory) pubLock(p *adapterPlan) lockEvidence {
	e := lockEvidence{manager: "pub", support: ecosystems.Default}
	needs := dependenciesNone
	for _, m := range p.unit.Members {
		fact := dependenciesUnknown
		if doc, ok := a.yamlMapping(m); ok && doc != nil {
			fact = keyFact(doc, "dependencies", "dev_dependencies")
		}
		needs = widen(needs, fact)
	}
	e.slots = []lockSlot{p.slot(p.unit.Root, needs, "pubspec.lock")}
	if slices.Contains(p.unit.ReasonCodes, "pub_workspace_owner_unknown") {
		e.doubt("ancestor_workspace_uninspected")
	}
	if slices.Contains(p.unit.ReasonCodes, "nested_lock_ownership") {
		e.doubt("nested_lockfiles")
	}
	return e
}

var swiftRemotePackage = regexp.MustCompile(`\.package\s*\(\s*((name\s*:\s*"[^"]*"\s*,\s*)?url\s*:|id\s*:)`)

// A package that an app or another package uses locally has no lockfile of its
// own. Its resolved versions belong to the root package or Xcode project.
func (a *adapterInventory) swiftLock(p *adapterPlan) lockEvidence {
	name := p.root()
	e := lockEvidence{manager: "swift", support: ecosystems.Default}
	needs := dependenciesUnknown
	if text, ok := a.text(name); ok {
		needs = programFact([]byte(text), swiftRemotePackage, "//", []string{"/*", `"""`})
	}
	e.slots = []lockSlot{p.slot(p.unit.Root, needs, "Package.resolved")}
	for _, other := range a.paths {
		if a.lockWork--; a.lockWork < 0 {
			break
		}
		if other != name && other != path.Join(p.unit.Root, "Package.resolved") {
			// Any other package or resolved file could own this package.
			e.doubt("possible_owner_elsewhere")
			break
		}
	}
	return e
}

var mixPackage = regexp.MustCompile(`\{\s*:[a-z][A-Za-z0-9_]*\s*,\s*("|~r|(git|github|path|hex|organization)\s*:)`)

func (a *adapterInventory) mixLock(p *adapterPlan) lockEvidence {
	name := p.root()
	e := lockEvidence{manager: "mix", support: ecosystems.Default}
	text, ok := a.text(name)
	needs := dependenciesUnknown
	if ok {
		needs = programFact([]byte(text), mixPackage, "#", []string{`"""`, "'''"})
	}
	e.slots = []lockSlot{p.slot(p.unit.Root, needs, "mix.lock")}
	if code := uncommented(text, "#"); strings.Contains(code, "lockfile:") || strings.Contains(code, ":lockfile") {
		e.doubt("lockfile_location_configured")
	}
	if a.above("mix", p.unit.Root, func(dir string) bool { return a.has(path.Join(dir, "mix.exs")) }) {
		e.doubt("ancestor_project")
	}
	return e
}

var (
	terraformBackend  = regexp.MustCompile(`^\s*(backend\s+"|cloud\s*\{)`)
	terraformProvider = regexp.MustCompile(`^\s*(provider\s+"|(resource|data|ephemeral)\s+"[a-z0-9-]+_|required_providers\b)`)
	terraformBuiltin  = regexp.MustCompile(`^\s*(resource|data)\s+"terraform_(data|remote_state)"`)
)

// Only a root module has a lockfile. A backend or cloud block proves that a
// directory is one. Without it the directory might be a shared module.
func (a *adapterInventory) terraformLock(p *adapterPlan) lockEvidence {
	e := lockEvidence{manager: "terraform", support: ecosystems.Default}
	needs, root := dependenciesUnknown, false
	for _, m := range p.unit.Members {
		text, ok := a.text(m)
		if !ok || strings.HasSuffix(m, ".json") {
			continue
		}
		kept := []string{}
		for _, line := range strings.Split(text, "\n") {
			if !terraformBuiltin.MatchString(line) && !strings.HasPrefix(strings.TrimSpace(line), "//") {
				kept = append(kept, line)
			}
		}
		data := []byte(strings.Join(kept, "\n"))
		if programFact(data, terraformProvider, "#", []string{"/*", "<<"}) == dependenciesDeclared {
			needs = dependenciesDeclared
		}
		root = root || programFact(data, terraformBackend, "#", []string{"/*", "<<"}) == dependenciesDeclared
	}
	e.slots = []lockSlot{p.slot(p.unit.Root, needs, ".terraform.lock.hcl")}
	if !root {
		e.doubt("root_module_unconfirmed")
	}
	return e
}

func (a *adapterInventory) helmLock(p *adapterPlan) lockEvidence {
	e := lockEvidence{manager: "helm", support: ecosystems.Default}
	root := p.unit.Root
	chart, ok := a.yamlMapping(path.Join(root, "Chart.yaml"))
	needs := dependenciesUnknown
	if ok {
		needs = keyFact(chart, "dependencies")
	}
	lock := "Chart.lock"
	if version, _ := chart["apiVersion"].(string); version == "v1" {
		// Helm 2 charts list dependencies in a second file.
		requirements, readable := a.yamlMapping(path.Join(root, "requirements.yaml"))
		lock, needs = "requirements.lock", dependenciesUnknown
		if readable {
			needs = keyFact(requirements, "dependencies")
		}
	}
	e.slots = []lockSlot{p.slot(root, needs, lock, "Chart.lock", "requirements.lock")}
	return e
}

func (a *adapterInventory) dbtLock(p *adapterPlan) lockEvidence {
	e := lockEvidence{manager: "dbt", support: ecosystems.Default}
	needs := dependenciesNone
	for _, base := range []string{"packages.yml", "dependencies.yml"} {
		fact := dependenciesUnknown
		if doc, ok := a.yamlMapping(path.Join(p.unit.Root, base)); ok {
			fact = keyFact(doc, "packages")
		}
		needs = widen(needs, fact)
	}
	e.slots = []lockSlot{p.slot(p.unit.Root, needs, "package-lock.yml")}
	return e
}

var (
	nugetPackageReference = regexp.MustCompile(`<PackageReference\s[^>]*\bInclude\s*=`)
	nugetLockEnabled      = regexp.MustCompile(`(?i)<RestorePackagesWithLockFile>\s*true\s*<`)
)

// nugetLock answers without the lockfile module. JoinLockfiles replaces it with
// the module's fuller evaluation when that ran.
func (a *adapterInventory) nugetLock(p *adapterPlan) lockEvidence {
	name := p.root()
	e := lockEvidence{manager: "nuget", support: ecosystems.OptIn}
	needs, enabled, legacy := dependenciesUnknown, false, false
	slot := lockSlot{expected: []string{path.Join(p.unit.Root, "packages.lock.json")}}
	locks := map[string]bool{path.Join(p.unit.Root, "packages.lock.json"): true, path.Join(p.unit.Root, resolutionrules.NuGetProjectLockName(name)): true}
	for target, roles := range p.inputs {
		if roles["lockfile"] && locks[target] {
			slot.observed = append(slot.observed, target)
		}
		legacy = legacy || roles["legacy-packages"] && path.Dir(target) == p.unit.Root
		if !roles["manifest-or-import"] || nugetProject(target) && target != name {
			continue
		}
		original, _ := a.text(target)
		text := uncommentedXML(original)
		if nugetPackageReference.MatchString(text) {
			needs = dependenciesDeclared
		}
		enabled = enabled || nugetLockEnabled.MatchString(text)
		if strings.Contains(text, "NuGetLockFilePath") || strings.Contains(original, "<![CDATA[") {
			e.doubt("lockfile_location_configured")
		}
	}
	if legacy && needs != dependenciesDeclared {
		return lockEvidence{manager: "nuget", support: ecosystems.None, notes: []string{"packages_config_lists_versions"}}
	}
	if enabled {
		e.note("locking_enabled")
	} else {
		e.note("locking_not_enabled")
	}
	slot.needs = needs
	e.slots = []lockSlot{slot}
	return e
}

// gradleLock reads the scripts that buildGradle already selected. Locking is
// opt-in, so an absent lockfile is reported with the setting that was seen.
func gradleLock(u *Unit, files map[string]AdapterFile, included bool) *mapdoc.ResolutionLockfile {
	e := lockEvidence{manager: "gradle", support: ecosystems.OptIn}
	declared := map[string]bool{}
	for _, d := range u.GradleDependencies {
		declared[d.Evidence] = true
	}
	observed := map[string][]string{}
	for _, in := range u.Inputs {
		dir := path.Dir(in.Path)
		switch {
		case isLegacyGradleLock(in.Path):
			dir = path.Dir(path.Dir(dir))
			observed[dir] = append(observed[dir], in.Path)
		case path.Base(in.Path) == "gradle.lockfile":
			observed[dir] = append(observed[dir], in.Path)
		}
	}
	enabled := false
	for _, in := range u.Inputs {
		if !slices.Contains(in.Roles, "settings") && !slices.Contains(in.Roles, "build-script") {
			continue
		}
		f := files[in.Path]
		if f.Status != "complete" {
			e.doubt("build_logic_uninspected")
			continue
		}
		locking, moved, external := gradleLocking(in.Path, f.Data)
		enabled = enabled || locking
		if moved {
			e.doubt("lockfile_location_configured")
		}
		if external {
			e.doubt("build_logic_uninspected")
		}
	}
	// Convention code can turn locking on or move the lockfile.
	if included || slices.Contains(u.ReasonCodes, "gradle_buildsrc_uninspected") {
		e.doubt("build_logic_uninspected")
	}
	if enabled {
		e.note("locking_enabled")
	} else {
		e.note("locking_not_enabled")
	}
	for _, m := range u.Members {
		if !gradleBuild(m) {
			continue
		}
		dir := path.Dir(m)
		slot := lockSlot{expected: []string{path.Join(dir, "gradle.lockfile")}, observed: observed[dir]}
		if declared[m] {
			slot.needs = dependenciesDeclared
		}
		e.slots = append(e.slots, slot)
	}
	if len(e.slots) == 0 {
		e.slots = []lockSlot{{expected: []string{path.Join(u.Root, "gradle.lockfile")}, observed: observed[u.Root]}}
	}
	if vendored(u.Root) {
		e.doubt("vendored_source")
	}
	return e.observation()
}

// gradleLocking looks for the locking block outside comments and strings.
func gradleLocking(name string, data []byte) (enabled, moved, external bool) {
	text := string(data)
	external = strings.Contains(text, "dependency-lock") // Third-party plugins write their own files.
	if !strings.Contains(text, "ependencyLocking") && !strings.Contains(text, "apply") {
		return false, false, external
	}
	tokens, ok := gradlelexer.Script(data, strings.HasSuffix(name, ".kts"))
	if !ok {
		return false, false, true
	}
	for i, t := range tokens {
		if t.Literal {
			continue
		}
		switch t.Value {
		case "dependencyLocking", "activateDependencyLocking", "lockAllConfigurations":
			enabled = true
		case "lockFile":
			moved = true
		case "from":
			// apply from: "file" and apply(from = "file") load another script.
			external = external || i > 0 && tokens[i-1].Value == "apply" || i > 1 && tokens[i-2].Value == "apply"
		}
	}
	return enabled, enabled && moved, external
}

// JoinLockfiles keeps this observation consistent with the lockfile module,
// which evaluates npm and NuGet projects in more depth. Where they differ, the
// module supplies the NuGet answer and the more cautious npm answer wins.
func JoinLockfiles(r *Fragment, report *lockfiles.Report) {
	if r == nil || report == nil {
		return
	}
	contexts := make(map[string]*lockfiles.Context, len(report.Contexts))
	for i := range report.Contexts {
		contexts[report.Contexts[i].ManifestPath] = &report.Contexts[i]
	}
	for i := range r.Units {
		u := &r.Units[i]
		l := u.Lockfile
		if l == nil || l.Manager != u.Ecosystem || l.Support == string(ecosystems.None) {
			continue
		}
		c := contexts[strings.TrimPrefix(u.ID, u.Ecosystem+":")]
		if c == nil || c.Ecosystem != u.Ecosystem || c.AssociationState == l.State || c.AssociationState == "unsupported" {
			continue
		}
		switch {
		case l.State == lockObserved:
			// The file is present, but the module could not tie it to the project.
			l.Reasons = unique(append(l.Reasons, "lockfile_association_unresolved"))
		case u.Ecosystem == "nuget" && c.AssociationState == lockMissing:
			// The module does not name the path that a custom setting selects,
			// and it knows nothing about the remaining doubts.
			reasons := slices.DeleteFunc(slices.Clone(l.Reasons), func(s string) bool { return s == "dependencies_unknown" })
			if c.NuGetEvidence == nil || c.NuGetEvidence.LockPathBasis != "conventional" || slices.ContainsFunc(reasons, func(s string) bool { return s != "locking_enabled" && s != "locking_not_enabled" }) {
				continue
			}
			l.State, l.Reasons = lockMissing, reasons
			if len(l.ExpectedPaths) == 0 {
				l.ExpectedPaths = []string{path.Join(u.Root, "packages.lock.json")}
			}
		case u.Ecosystem == "nuget" && c.AssociationState == lockNotApplicable:
			l.State, l.ExpectedPaths = lockNotApplicable, []string{}
			l.Reasons = []string{"no_declared_dependencies"}
		case l.State == lockMissing:
			l.State = lockIndeterminate
			l.Reasons = unique(append(l.Reasons, "lockfile_association_unresolved"))
		}
	}
}
