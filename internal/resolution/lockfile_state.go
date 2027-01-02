package resolution

import (
	"bytes"
	"context"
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
	maxObservedLocks = 4096
)

// nugetStepsPerWork lets a repository with a thousand projects share property
// and package version files of several thousand lines.
const nugetStepsPerWork = 100

// lockSlot is one place where the package manager would write a lockfile.
type lockSlot struct {
	expected []string
	observed []string
	needs    dependencyFact
	// doubts are reasons that only concern this place.
	doubts []string
}

// lockEvidence collects what one unit shows. Doubts are reasons that the
// lockfile could exist somewhere else. Each one rules out "missing". Notes
// explain an absent lockfile without changing the state. Remarks qualify an
// observed one.
type lockEvidence struct {
	// moved means that a setting names another location, so a file at the usual
	// place is not the lockfile of this unit.
	moved   bool
	manager string
	support ecosystems.Support
	slots   []lockSlot
	doubts  []string
	notes   []string
	remarks []string
	// split means that each workspace member keeps a lockfile of its own.
	split bool
}

func (e *lockEvidence) doubt(reason string)  { e.doubts = append(e.doubts, reason) }
func (e *lockEvidence) note(reason string)   { e.notes = append(e.notes, reason) }
func (e *lockEvidence) remark(reason string) { e.remarks = append(e.remarks, reason) }

// question records a setting that could select another lockfile. It qualifies an
// observed lockfile too, because that file could be left over.
func (e *lockEvidence) question(reason string) {
	e.doubt(reason)
	e.remark(reason)
}

// relocate records a setting that names another lockfile.
func (e *lockEvidence) relocate() {
	e.moved = true
	e.doubt("lockfile_location_configured")
}

// disable records a setting that turns the lockfile off.
func (e *lockEvidence) disable() {
	e.note("disabled_by_setting")
	e.remark("disabled_by_setting")
}

// flag reads a boolean setting. A value that cannot be determined is a doubt.
func (e *lockEvidence) flag(s setting, unset bool) bool {
	value, known := s.flag()
	if !known {
		e.question("lockfile_settings_unresolved")
	}
	if !s.set || !known {
		return unset
	}
	return value
}

// see adds an existing lockfile to a slot. A symbolic link shows neither that
// its target exists nor that it is a lockfile. A file that was too large to read
// is still there.
func (e *lockEvidence) see(s *lockSlot, f AdapterFile) {
	switch {
	case f.Status == "nonregular":
		s.doubts = append(s.doubts, "lockfile_uninspected")
		return
	case f.Status != "complete":
		e.remark("lockfile_uninspected")
	}
	s.observed = append(s.observed, f.Path)
}

// observation reduces the evidence to one state. "missing" needs a supported
// lockfile, a declared dependency and no doubt about the location.
func (e *lockEvidence) observation() *mapdoc.ResolutionLockfile {
	o := &mapdoc.ResolutionLockfile{Manager: e.manager, Support: string(e.support), State: lockNotApplicable, ExpectedPaths: []string{}, Paths: []string{}, Reasons: []string{}}
	if e.support == ecosystems.None {
		o.Reasons = unique(append([]string{"lockfile_not_supported"}, e.notes...))
		return o
	}
	// Name the places that certainly need a lockfile. Without any, name the
	// places that might. A gap is a place that certainly has none.
	var declared, possible, gaps []string
	doubts := slices.Clone(e.doubts)
	needs := dependenciesNone
	for _, s := range e.slots {
		if e.moved {
			if len(s.observed) > 0 {
				// A lockfile was used here once, so there is something to lock.
				needs = widen(needs, dependenciesUnknown)
			}
			s.observed, s.expected = nil, nil
		}
		needs = widen(needs, s.needs)
		o.Paths = append(o.Paths, s.observed...)
		if len(s.observed) == 0 {
			doubts = append(doubts, s.doubts...)
		}
		switch {
		case len(s.observed) > 0:
		case s.needs == dependenciesDeclared:
			declared = append(declared, s.expected...)
			if len(e.doubts)+len(s.doubts) == 0 {
				gaps = append(gaps, s.expected...)
			}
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
		o.ExpectedPaths = append([]string{}, gaps...)
		o.Reasons = append(o.Reasons, e.remarks...)
		if len(declared) > 0 {
			o.Reasons = append(o.Reasons, doubts...)
		}
		if len(gaps) > 0 {
			o.Reasons = append(o.Reasons, "members_without_lockfile")
		}
	case needs == dependenciesNone:
		o.ExpectedPaths = []string{}
		o.Reasons = append(o.Reasons, "no_declared_dependencies")
	case len(doubts) > 0 || needs == dependenciesUnknown || e.support == ecosystems.Unknown || len(o.ExpectedPaths) == 0:
		o.State = lockIndeterminate
		o.Reasons = append(o.Reasons, doubts...)
		if needs == dependenciesUnknown {
			o.Reasons = append(o.Reasons, "dependencies_unknown")
		}
		if e.support == ecosystems.Unknown {
			o.Reasons = append(o.Reasons, "package_manager_unknown")
		}
		if len(o.Reasons) == 0 {
			o.Reasons = append(o.Reasons, "expected_path_unknown")
		}
	default:
		o.State = lockMissing
	}
	if o.State == lockMissing || o.State == lockIndeterminate {
		o.Reasons = append(o.Reasons, e.notes...)
	}
	o.ExpectedPaths = unique(o.ExpectedPaths)
	o.Reasons = unique(o.Reasons)
	return o
}

// boundLockfiles shortens long path lists after every check has used them.
func boundLockfiles(units []Unit) {
	for i := range units {
		l := units[i].Lockfile
		if l == nil {
			continue
		}
		if len(l.ExpectedPaths) > maxExpectedLocks {
			l.ExpectedPaths = slices.Clone(l.ExpectedPaths[:maxExpectedLocks])
			l.Reasons = unique(append(l.Reasons, "expected_paths_truncated"))
		}
		if len(l.Paths) > maxObservedLocks {
			l.Paths = slices.Clone(l.Paths[:maxObservedLocks])
			l.Reasons = unique(append(l.Reasons, "paths_truncated"))
		}
	}
}

// qualifyLockfile withdraws answers that depend on having seen every file. An
// observed lockfile stays observed, but its gaps are no longer confirmed.
func qualifyLockfile(u *Unit, reason string) {
	l := u.Lockfile
	if l == nil || l.Support == string(ecosystems.None) {
		return
	}
	if l.State != lockObserved {
		l.State = lockIndeterminate
		l.Reasons = slices.DeleteFunc(l.Reasons, func(r string) bool { return r == "no_declared_dependencies" })
	} else if len(l.ExpectedPaths) > 0 {
		l.ExpectedPaths = []string{}
		l.Reasons = slices.DeleteFunc(l.Reasons, func(r string) bool { return r == "members_without_lockfile" })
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
// their own lockfile in place of the one that the build tool supports. Names
// from cutoff on were left out of the inventory, so any directory that could
// hold one is in doubt too.
//
// An observed workspace lockfile can have members that keep their own. Such a
// member is only a gap without these doubts.
func questionMissing(r *Fragment, cutoff string, omitted bool) {
	const reason = "unrecognized_lockfile_name"
	dirs := map[string]bool{}
	for _, u := range r.Unassigned {
		if u.Reason == reason {
			dirs[path.Dir(u.Path)] = true
		}
	}
	if len(dirs) == 0 && !omitted {
		return
	}
	hidden := func(dir string) bool {
		// "\xff" sorts after every name in the directory.
		return omitted && (dir == "." || dir+"/\xff" >= cutoff)
	}
	for i := range r.Units {
		u := &r.Units[i]
		l := u.Lockfile
		if l == nil {
			continue
		}
		if l.State == lockObserved && len(l.ExpectedPaths) > 0 {
			l.ExpectedPaths = slices.DeleteFunc(l.ExpectedPaths, func(p string) bool {
				dir := path.Dir(p)
				switch {
				case dirs[dir]:
					l.Reasons = append(l.Reasons, reason)
				case hidden(dir):
					l.Reasons = append(l.Reasons, "inventory_incomplete")
				default:
					return false
				}
				return true
			})
			if len(l.ExpectedPaths) == 0 {
				l.Reasons = slices.DeleteFunc(l.Reasons, func(r string) bool { return r == "members_without_lockfile" })
			}
			l.Reasons = unique(l.Reasons)
			continue
		}
		if l.State != lockMissing {
			continue
		}
		near := func(found func(string) bool) bool {
			return found(u.Root) || slices.ContainsFunc(l.ExpectedPaths, func(p string) bool { return found(path.Dir(p)) })
		}
		if near(func(dir string) bool { return dirs[dir] }) {
			qualifyLockfile(u, reason)
		} else if near(hidden) {
			qualifyLockfile(u, "inventory_incomplete")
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
	if p.unit.Coverage.LocalMembership == "partial" {
		switch p.unit.Ecosystem {
		case "npm", "yarn", "pnpm", "bun", "cargo", "python", "pub":
			// A member that was not found or read could declare a dependency.
			for i := range e.slots {
				e.slots[i].needs = widen(e.slots[i].needs, dependenciesUnknown)
			}
		}
	}
	for _, code := range p.unit.ReasonCodes {
		switch code {
		case "ancestor_workspace_uninspected", "competing_roots":
			e.doubt(code)
		case "nested_lock_ownership":
			if !e.split {
				e.doubt("nested_lockfiles")
			}
		case "conflicting_package_manager":
			e.doubt("other_manager_lockfile")
		}
	}
	if a.local[p.root()] {
		// Another project uses this one by path and locks its dependencies.
		e.doubt("possible_owner_elsewhere")
	}
	if len(a.unreadRoots) > 0 && a.above("unread", p.unit.Root, func(dir string) bool { return a.unreadRoots[dir] }) {
		e.doubt("ancestor_workspace_uninspected")
	}
	if vendored(p.unit.Root) {
		e.doubt("vendored_source")
	}
	// Another file group can hold the expected lockfile. If that group is
	// incomplete, its absence proves nothing.
	for i := range e.slots {
		s := &e.slots[i]
		for _, name := range s.expected {
			if _, omitted := a.limits.Omitted[AdapterGroup(name)]; omitted {
				s.doubts = append(s.doubts, "inventory_incomplete")
			}
			if f, exists := a.shared[name]; exists && len(s.observed) == 0 {
				// The file is there, but this unit does not own it.
				if f.Status == "nonregular" {
					s.doubts = append(s.doubts, "lockfile_uninspected")
				} else {
					s.doubts = append(s.doubts, "lockfile_association_unresolved")
				}
			}
		}
	}
	o := e.observation()
	if slices.ContainsFunc(o.ExpectedPaths, func(p string) bool { return !ValidPath(p) }) {
		// The map format cannot name this place. No adapter should get here.
		o = &mapdoc.ResolutionLockfile{Manager: e.manager, Support: string(e.support), State: lockIndeterminate, ExpectedPaths: []string{}, Paths: []string{}, Reasons: []string{"expected_path_unknown"}}
	}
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
func (a *adapterInventory) slot(p *adapterPlan, e *lockEvidence, dir string, needs dependencyFact, expected string, others ...string) lockSlot {
	s := lockSlot{needs: needs, expected: []string{path.Join(dir, expected)}}
	for _, name := range append([]string{expected}, others...) {
		if target := path.Join(dir, name); p.inputs[target] != nil {
			e.see(&s, a.files[target])
		}
	}
	return s
}

// findLocal records each project that another project uses by path.
func (a *adapterInventory) findLocal(plans []*adapterPlan) {
	a.local = map[string]bool{}
	for _, p := range plans {
		for _, link := range p.unit.Relationships {
			switch link.Kind {
			case "local-path-dependency", "composer-path-repository", "local-package-dependency", "uv-source-path", "uv-local-dependency",
				"python-path-dependency", "pub-path-dependency", "mix-path-dependency":
				if !slices.Contains(p.unit.Members, link.To) {
					a.local[link.To] = true
				}
			}
		}
	}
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
	if lock, subspaces, listed := a.rushLock(root); listed {
		e.manager = "rush"
		a.optional(p, subspaces, "manager-config")
		slot := lockSlot{needs: needs}
		if lock == "" {
			e.doubt("rush_configuration_unresolved")
		} else if slot.expected = []string{lock}; a.adopt(p, lock, "lockfile") {
			e.see(&slot, a.files[lock])
		}
		e.slots = []lockSlot{slot}
		return e
	}
	if pkg.unsupportedManager {
		e.manager, e.support = unknownManager, ecosystems.Unknown
		e.slots = []lockSlot{{needs: needs}}
		return e
	}
	if pkg.severalManagers {
		// packageManager wins, but the lockfile could come from the other one.
		e.question("several_package_managers")
	}
	if manager == "npm" && !pkg.explicitManager && !a.has(path.Join(root, "package-lock.json")) && !a.has(path.Join(root, "npm-shrinkwrap.json")) {
		// Nothing in the project names a manager. An enclosing project is
		// the best evidence.
		e.note("package_manager_assumed")
		e.manager = a.nodeManagerAbove(&e, root)
		if a.denoProject(root) || a.has(path.Join(root, "bunfig.toml")) {
			// Deno can install the packages and lock them in deno.lock. Only Bun
			// reads bunfig.toml, but a project can use it for tests alone.
			e.doubt("other_manager_project")
		} else if a.hiddenAround("deno", root, "deno.json", "deno.jsonc") {
			e.doubt("inventory_incomplete")
		}
	}
	names := nodeLocks[e.manager]
	e.slots = []lockSlot{a.slot(p, &e, root, needs, names[0], names[1:]...)}
	if a.angularProject(root) {
		// The workspace root installs its libraries. Their own manifests only
		// describe what gets published.
		e.doubt("possible_owner_elsewhere")
	}
	if pkg.unity {
		// The project that uses the package holds packages-lock.json.
		e.doubt("possible_owner_elsewhere")
	}
	a.nodeLockSettings(p, &e, pkg)
	if !pkg.workspace && (len(pkg.workspaceRefs) > 0 || pkg.catalogRefs) {
		e.doubt("workspace_root_unobserved")
	}
	for name, roles := range p.inputs {
		if roles["nested-lock"] && !(e.split && path.Base(name) == "pnpm-lock.yaml") {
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

// denoProject reports whether a Deno configuration sits in or above a directory.
func (a *adapterInventory) denoProject(root string) bool {
	config := func(dir string) bool {
		_, plain := a.shared[path.Join(dir, "deno.json")]
		_, comments := a.shared[path.Join(dir, "deno.jsonc")]
		return plain || comments
	}
	return config(root) || a.above("deno", root, config)
}

// hidden reports whether the inventory left this file out. Its absence then
// proves nothing. Only the first omitted name of each group is known.
func (a *adapterInventory) hidden(name string) bool {
	if _, exists := a.shared[name]; exists {
		return false
	}
	cutoff, omitted := a.limits.Omitted[AdapterGroup(name)]
	return omitted && name >= cutoff
}

// hiddenAround applies hidden to names in a directory and in each one above it.
func (a *adapterInventory) hiddenAround(question, root string, names ...string) bool {
	if len(a.limits.Omitted) == 0 {
		return false
	}
	any := func(dir string) bool {
		return slices.ContainsFunc(names, func(base string) bool { return a.hidden(path.Join(dir, base)) })
	}
	return any(root) || a.above("hidden "+question, root, any)
}

// nodeManagerAbove returns the manager of the project itself when its settings
// show one, or that of the nearest enclosing project.
func (a *adapterInventory) nodeManagerAbove(e *lockEvidence, dir string) string {
	// Only Yarn reads these files.
	if a.has(path.Join(dir, ".yarnrc.yml")) || a.has(path.Join(dir, ".yarnrc")) {
		return "yarn"
	}
	for dir != "." {
		dir = path.Dir(dir)
		if a.lockWork--; a.lockWork < 0 {
			break
		}
		if a.has(path.Join(dir, "pnpm-workspace.yaml")) {
			// pnpm runs from the workspace, whose patterns leave this project out.
			e.doubt("possible_owner_elsewhere")
			return "pnpm"
		}
		if n, ok := a.node[path.Join(dir, "package.json")]; ok && !n.unsupportedManager {
			return n.manager
		}
	}
	return "npm"
}

// yarnLockFlag matches the classic options that stop an install from writing a
// lockfile. Classic Yarn has no option that moves it, and only the plain word
// true turns an option on.
var yarnLockFlag = regexp.MustCompile(`(?m)^("?)--((?:install\.)?(?:no|pure)-lockfile)"? +(true|false)[ \t]*(?:#.*)?\r?$`)

// yarnConfig is what one .yarnrc.yml or .yarnrc says about the lockfile.
type yarnConfig struct {
	name   setting
	off    map[string]bool // By option of a .yarnrc.
	unread bool
}

func (a *adapterInventory) yarnConfig(name string) yarnConfig {
	if c, known := a.yarn[name]; known {
		return c
	}
	var c yarnConfig
	text, ok := a.text(name)
	switch {
	case !ok:
		c.unread = true
	case path.Base(name) == ".yarnrc":
		c.off = map[string]bool{}
		for _, m := range yarnLockFlag.FindAllStringSubmatch(text, -1) {
			c.off[m[2]] = m[3] == "true" // The last line wins.
		}
	case strings.TrimSpace(text) != "":
		doc, readable := a.yamlMapping(name)
		c.unread = !readable
		if raw, present := doc["lockfileFilename"]; present {
			// A quoted "null" is text here too.
			value, isText := raw.(string)
			c.name = setting{value: value, set: true, unresolved: !isText || strings.TrimSpace(value) == "" || strings.Contains(value, "${")}
		}
	}
	if a.yarn == nil {
		a.yarn = map[string]yarnConfig{}
	}
	a.yarn[name] = c
	return c
}

// nodeLockSettings applies committed settings that turn a lockfile off, rename
// it or split it across workspace members.
func (a *adapterInventory) nodeLockSettings(p *adapterPlan, e *lockEvidence, pkg nodePackage) {
	root := p.unit.Root
	// open returns a settings file and doubts the answer if it was not read.
	open := func(base string) []byte {
		name := path.Join(root, base)
		text, ok := a.text(name)
		if !ok && a.has(name) {
			e.question("lockfile_settings_uninspected")
		}
		return []byte(text)
	}
	switch e.manager {
	case "npm":
		if !e.flag(iniSetting(open(".npmrc"), "packagelock"), true) {
			e.disable()
		}
	case "yarn":
		// Yarn merges the settings of every enclosing directory. The nearest wins.
		named, flags := false, map[string]bool{}
		for dir := root; ; dir = path.Dir(dir) {
			for _, base := range []string{".yarnrc.yml", ".yarnrc"} {
				name := path.Join(dir, base)
				// Classic Yarn takes no lockfile setting from the first file, and
				// modern releases do not read the second one.
				classic := base == ".yarnrc"
				if !a.has(name) || classic && pkg.major > 1 || !classic && pkg.major == 1 {
					continue
				}
				c := a.yarnConfig(name)
				if c.unread {
					e.question("lockfile_settings_uninspected")
				}
				for option, off := range c.off {
					if _, nearer := flags[option]; !nearer {
						flags[option] = off
					}
				}
				if c.name.set && !named {
					named = true
					switch {
					case pkg.major >= 4 || c.name.unresolved:
						// Yarn 4 has no such setting and stops.
						e.question("lockfile_settings_unresolved")
					case c.name.value == "yarn.lock":
					case pkg.major == 0:
						e.question("lockfile_location_configured")
					default:
						e.relocate()
					}
				}
			}
			if a.lockWork--; dir == "." || a.lockWork < 0 {
				break
			}
		}
		for _, off := range flags {
			if off {
				e.disable()
			}
		}
	case "pnpm":
		npmrc := open(".npmrc")
		var workspace map[string]any
		if text := open("pnpm-workspace.yaml"); len(bytes.TrimSpace(text)) > 0 {
			var readable bool
			if workspace, readable = a.yamlMapping(path.Join(root, "pnpm-workspace.yaml")); !readable {
				e.question("lockfile_settings_uninspected")
			}
		}
		// Since version 11, pnpm reads only registry, credential and network
		// settings from .npmrc. Without a version the setting might not apply.
		option := func(key string) (s setting, unsure bool) {
			if s := yamlSetting(workspace, key); s.set || pkg.major >= 11 {
				return s, false
			}
			s = iniSetting(npmrc, key)
			return s, s.set && pkg.major == 0
		}
		// Without a version, the lockfile is absent whether this applies or not.
		lockfile, _ := option("lockfile")
		if !e.flag(lockfile, true) {
			e.disable()
		}
		dir, unsure := option("lockfiledir")
		switch {
		case dir.unresolved:
			e.question("lockfile_settings_unresolved")
		case !dir.set || path.Clean(dir.value) == ".":
		case unsure:
			e.question("lockfile_location_configured")
		default:
			e.relocate()
		}
		branch, _ := option("gitbranchlockfile")
		if e.flag(branch, false) {
			// pnpm falls back to the usual file for a branch without its own.
			e.question("lockfile_location_configured")
		}
		shared, unsure := option("sharedworkspacelockfile")
		// An explicit directory makes the members share one lockfile after all.
		if pkg.workspace && !e.flag(shared, true) && !dir.set {
			if unsure {
				e.doubt("lockfile_settings_unresolved")
			}
			e.split = true
			e.slots = nil
			for _, m := range p.unit.Members {
				e.slots = append(e.slots, a.slot(p, e, path.Dir(m), a.node[m].needs, "pnpm-lock.yaml"))
			}
		}
	case "bun":
		text := open("bunfig.toml")
		doc, err := declarations.ValidateTOML(text)
		if err != nil {
			e.question("lockfile_settings_uninspected")
		}
		install, _ := doc["install"].(map[string]any)
		lock, _ := install["lockfile"].(map[string]any)
		switch save := lock["save"].(type) {
		case nil:
		case bool:
			if !save {
				e.disable()
			}
		default:
			e.question("lockfile_settings_unresolved")
		}
		if lock["path"] != nil || lock["savePath"] != nil {
			e.question("lockfile_location_configured")
		}
	}
}

// rushConfig maps each project directory in rush.json to the lockfile that it
// shares. Rush keeps lockfiles below common/config, never beside a project. An
// empty path means that the files do not settle which one.
type rushConfig map[string]string

// angularProject reports whether the nearest enclosing angular.json lists root,
// or a directory above it, as one of its projects. A library can have further
// entry points below its root. It assumes so when that file cannot be read.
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
		if roots == nil {
			return true
		}
		for d := root; d != dir; d = path.Dir(d) {
			if a.lockWork--; a.lockWork < 0 || roots[d] {
				return true
			}
		}
		return false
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
		// A project is an object, or the directory of its own project.json.
		root, ok := item.(string)
		if project, object := item.(map[string]any); object {
			root, ok = project["root"].(string)
		}
		if ok {
			roots[path.Join(path.Dir(name), root)] = true
		}
	}
	return roots
}

// rushLock finds the shared lockfile when an enclosing rush.json lists a
// project. It also names the file that can split the lockfile into subspaces.
func (a *adapterInventory) rushLock(root string) (lock, subspaces string, listed bool) {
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
		lock, listed = config[root]
		return lock, path.Join(dir, rushSubspaces), listed
	}
	return "", "", false
}

const rushSubspaces = "common/config/rush/subspaces.json"

var (
	rushSubspace = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	// rushVersion is the pattern in the schema of rush.json. Rush stops when a
	// version does not match.
	rushVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9a-zA-Z.+-]+$`)
)

func (a *adapterInventory) readRush(name string) rushConfig {
	config, dir := rushConfig{}, path.Dir(name)
	doc, err := declarations.ValidateJSONC(a.files[name].Data)
	if err != nil {
		return config
	}
	// Rush requires exactly one package manager.
	shared, managers, invalid := "", 0, false
	for _, m := range []struct{ field, lock string }{{"pnpmVersion", "pnpm-lock.yaml"}, {"npmVersion", "npm-shrinkwrap.json"}, {"yarnVersion", "yarn.lock"}} {
		value, present := doc[m.field]
		version, _ := value.(string)
		if !present || value == "" {
			continue
		}
		managers++
		invalid = invalid || !rushVersion.MatchString(version)
		shared = path.Join(dir, "common/config/rush", m.lock)
	}
	if managers != 1 || invalid {
		shared = ""
	}
	// A subspace name counts only when the subspace configuration is enabled and
	// lists it. A split workspace keeps its files in the project.
	enabled, known := false, true
	subspaces := []any{"default"}
	if file := path.Join(dir, rushSubspaces); a.has(file) {
		settings, err := declarations.ValidateJSONC(a.files[file].Data)
		enabled, known = settings["subspacesEnabled"].(bool)
		known = known && err == nil && settings["splitWorkspaceCompatibility"] != true
		names, _ := settings["subspaceNames"].([]any)
		subspaces = append(subspaces, names...)
	} else if _, omitted := a.limits.Omitted["node"]; omitted {
		known = false
	}
	projects, _ := doc["projects"].([]any)
	for _, item := range projects {
		if a.lockWork--; a.lockWork < 0 {
			break
		}
		project, _ := item.(map[string]any)
		folder, _ := project["projectFolder"].(string)
		root := path.Join(dir, folder)
		if _, below := relativeUnder(dir, root); folder == "" || path.IsAbs(folder) || !below || root == dir || !ValidPath(root) {
			continue
		}
		lock := shared
		space := "default"
		if value, named := project["subspaceName"]; named {
			space, _ = value.(string)
		}
		switch {
		case lock == "" || !known || !rushSubspace.MatchString(space) || enabled && !slices.Contains(subspaces, any(space)):
			lock = ""
		case enabled:
			lock = path.Join(dir, "common/config/subspaces", space, path.Base(shared))
		case !a.has(shared) && a.has(path.Join(dir, "common/config/subspaces", space, path.Base(shared))):
			// The lockfile is where only an enabled subspace would keep it.
			lock = ""
		}
		if _, repeated := config[root]; repeated {
			lock = ""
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
				fact = keyFact(doc, nil, "dependencies", "dev-dependencies", "dev_dependencies", "build-dependencies", "build_dependencies",
					"target.*.dependencies", "target.*.dev-dependencies", "target.*.dev_dependencies", "target.*.build-dependencies", "target.*.build_dependencies")
			}
		}
		needs = widen(needs, fact)
	}
	e.slots = []lockSlot{a.slot(p, &e, p.unit.Root, needs, "Cargo.lock")}
	for name, roles := range p.inputs {
		if !roles["cargo-config"] {
			continue
		}
		doc, err := declarations.ValidateTOML(a.files[name].Data)
		if err != nil || a.files[name].Status != "complete" {
			e.question("lockfile_settings_uninspected")
		}
		resolver, _ := doc["resolver"].(map[string]any)
		for key := range resolver {
			if settingKey(key) == "lockfilepath" {
				// Only some releases of Cargo read this option.
				e.question("lockfile_location_configured")
			}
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
	tables := []any{doc}
	if targets, ok := doc["target"].(map[string]any); ok {
		for _, table := range targets {
			tables = append(tables, table)
		}
	}
	for _, table := range tables {
		sections, _ := table.(map[string]any)
		for _, section := range []string{"dependencies", "dev-dependencies", "dev_dependencies", "build-dependencies", "build_dependencies"} {
			if deps, _ := sections[section].(map[string]any); inherited(deps) {
				return true
			}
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
			// PHP writes an empty table as an empty list.
			needs = stringFact(without(doc, "require", composerPlatform.MatchString), dependenciesNone, "require")
			needs = widen(needs, stringFact(without(doc, "require-dev", composerPlatform.MatchString), dependenciesNone, "require-dev"))
			if config, _ := doc["config"].(map[string]any); config["lock"] == false {
				e.disable()
			}
		}
	}
	e.slots = []lockSlot{a.slot(p, &e, p.unit.Root, needs, "composer.lock")}
	return e
}

func isPythonItself(name string) bool { return strings.EqualFold(name, "python") }

// pythonDependencies reads the declaration tables of the common tools. The
// build-system table is left out because no lockfile covers it.
func pythonDependencies(doc map[string]any) dependencyFact {
	fact := keyFact(doc, nil, "project.dependencies", "project.optional-dependencies.*", "dependency-groups.*",
		"tool.uv.dev-dependencies", "tool.pdm.dev-dependencies.*", "tool.poetry.dev-dependencies", "tool.poetry.group.*.dependencies",
		"tool.rye.dev-dependencies")
	tool, _ := doc["tool"].(map[string]any)
	if pixi, ok := tool["pixi"].(map[string]any); ok {
		fact = widen(fact, keyFact(pixi, nil, ecosystems.ByID("pixi").Keys...))
	}
	if poetry, ok := tool["poetry"].(map[string]any); ok {
		fact = widen(fact, keyFact(without(poetry, "dependencies", isPythonItself), nil, "dependencies"))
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

var pythonTools = []struct{ id, lock string }{{"uv", "uv.lock"}, {"poetry", "poetry.lock"}, {"pdm", "pdm.lock"}, {"pixi", "pixi.lock"}, {"rye", ryeLocks[0]}}

// Rye writes one file for all dependencies and one without the development group.
var ryeLocks = []string{"requirements.lock", "requirements-dev.lock"}

// pythonProject is what one pyproject.toml shows about its package manager.
type pythonProject struct {
	needs        dependencyFact
	configured   map[string]bool
	ryeWorkspace bool
	// unmanaged means that uv ignores the project.
	unmanaged bool
	// pdmPylock means that PDM writes pylock.toml.
	pdmPylock bool
	// pdmMembers are the workspace patterns of PDM. pdmWorkspace also holds for
	// a table without readable patterns.
	pdmMembers   []string
	pdmWorkspace bool
	// invalid names each tool that rejects its own lockfile settings.
	invalid map[string]bool
	// inherits means that a source comes from a uv workspace root.
	inherits bool
}

func (a *adapterInventory) pythonProject(name string) pythonProject {
	if p, known := a.pyprojects[name]; known {
		return p
	}
	p := pythonProject{configured: map[string]bool{}, invalid: map[string]bool{}}
	text, ok := a.text(name)
	doc, err := declarations.ValidateTOML([]byte(text))
	if ok && err == nil {
		p.needs = pythonDependencies(doc)
		tool, _ := doc["tool"].(map[string]any)
		for _, t := range pythonTools {
			_, p.configured[t.id] = tool[t.id].(map[string]any)
		}
		uv, _ := tool["uv"].(map[string]any)
		if managed, present := uv["managed"]; present {
			value, valid := managed.(bool)
			p.unmanaged = valid && !value
			p.configured["uv"] = !p.unmanaged
			p.invalid["uv"] = !valid
		}
		if sources, _ := uv["sources"].(map[string]any); uv["workspace"] == nil {
			for _, value := range sources {
				// One source, or a list of sources with markers.
				entries, several := value.([]any)
				if !several {
					entries = []any{value}
				}
				for _, entry := range entries {
					table, _ := entry.(map[string]any)
					p.inherits = p.inherits || table["workspace"] == true
				}
			}
		}
		rye, _ := tool["rye"].(map[string]any)
		p.ryeWorkspace = rye["workspace"] != nil
		pdm, _ := tool["pdm"].(map[string]any)
		if workspace, present := pdm["workspace"]; present {
			p.pdmWorkspace = true
			table, _ := workspace.(map[string]any)
			members, _ := table["members"].([]any)
			for _, member := range members {
				if pattern, ok := member.(string); ok {
					p.pdmMembers = append(p.pdmMembers, strings.TrimSuffix(strings.TrimPrefix(pattern, "./"), "/"))
				}
			}
			if len(p.pdmMembers) > 0 {
				// Every member is a dependency of the workspace.
				p.needs = widen(p.needs, dependenciesUnknown)
			}
		}
		lock, _ := pdm["lock"].(map[string]any)
		format, present := lock["format"]
		p.pdmPylock = format == "pylock"
		p.invalid["pdm"] = present && !p.pdmPylock && format != "pdm"
	}
	if a.pyprojects == nil {
		a.pyprojects = map[string]pythonProject{}
	}
	a.pyprojects[name] = p
	return p
}

func (a *adapterInventory) pythonLock(p *adapterPlan) lockEvidence {
	name, root := p.root(), p.unit.Root
	switch base := path.Base(name); base {
	case "Pipfile":
		return a.pipenvLock(p, name)
	case "pyproject.toml", "setup.py", "setup.cfg":
	default:
		return lockEvidence{manager: "pip", support: ecosystems.None}
	}
	var project pythonProject
	needs := dependenciesNone
	for _, m := range p.unit.Members {
		fact := dependenciesUnknown
		if path.Base(m) == "pyproject.toml" {
			member := a.pythonProject(m)
			fact = member.needs
			if fact == dependenciesNone && (a.has(path.Join(path.Dir(m), "setup.py")) || a.has(path.Join(path.Dir(m), "setup.cfg"))) {
				fact = dependenciesUnknown
			}
			if m == name {
				project = member
			}
		}
		needs = widen(needs, fact)
	}
	configured, locked := map[string]bool{}, map[string]bool{}
	for id, ok := range project.configured {
		configured[id] = ok
	}
	uvConfig := path.Join(root, "uv.toml")
	if a.has(uvConfig) && !project.unmanaged {
		configured["uv"] = true
	}
	// Pixi reads pixi.toml in preference to pyproject.toml.
	if _, separate := a.shared[path.Join(root, "pixi.toml")]; separate {
		configured["pixi"] = false
	} else if a.adopt(p, path.Join(root, "pixi.lock"), "environment-input") {
		a.partial(p, "unsupported_python_lockfile")
	}
	if _, chart := a.shared[path.Join(root, "Chart.yaml")]; !chart && !a.hidden(path.Join(root, "Chart.yaml")) {
		// Helm 2 charts use the name requirements.lock too.
		for _, base := range ryeLocks {
			if a.has(path.Join(root, base)) {
				a.add(p, path.Join(root, base), "environment-input")
				a.partial(p, "unsupported_python_lockfile")
			}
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
		locked["rye"] = locked["rye"] || slices.Contains(ryeLocks, path.Base(target))
	}
	owner, several := pythonOwner(configured, locked)
	e := lockEvidence{manager: owner, support: ecosystems.Default}
	if a.hidden(path.Join(root, "pixi.toml")) || a.hidden(path.Join(root, "pixi.lock")) {
		e.doubt("inventory_incomplete")
	}
	if project.invalid[owner] {
		e.question("lockfile_settings_unresolved")
	}
	if owner == "uv" && a.has(uvConfig) {
		text, ok := a.text(uvConfig)
		if _, err := declarations.ValidateTOML([]byte(text)); !ok || err != nil {
			e.question("lockfile_settings_uninspected")
		}
	}
	slot := lockSlot{needs: needs}
	see := func(target string) {
		if p.inputs[target] != nil {
			e.see(&slot, a.files[target])
		}
	}
	for _, target := range standard {
		if owner == unknownManager || owner == "pdm" && project.pdmPylock && path.Base(target) == "pylock.toml" {
			see(target)
		} else {
			// An export does not show that the tool's own lockfile exists.
			e.doubt("other_manager_lockfile")
		}
	}
	for _, t := range pythonTools {
		target := path.Join(root, t.lock)
		switch {
		case owner == "pdm" && t.id == owner && len(slot.observed) > 0:
			// PDM reads pdm.lock only until pylock.toml exists.
		case owner == t.id:
			slot.expected = []string{target}
			see(target)
			if owner == "rye" {
				see(path.Join(root, ryeLocks[1]))
			}
		case locked[t.id] && owner == unknownManager:
			see(target)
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
	if owner == "pdm" && project.pdmPylock {
		slot.expected = []string{path.Join(root, "pylock.toml")}
	}
	if project.inherits {
		e.doubt("workspace_root_unobserved")
	}
	if configured["rye"] && a.above("rye", root, func(dir string) bool {
		parent := path.Join(dir, "pyproject.toml")
		return a.has(parent) && a.pythonProject(parent).ryeWorkspace
	}) {
		e.doubt("ancestor_workspace_uninspected")
	}
	if owner == "pdm" && a.pdmMember(root) {
		// The workspace root locks its members, even beside a file of their own.
		e.question("ancestor_workspace_uninspected")
	}
	e.slots = []lockSlot{slot}
	return e
}

// pdmMember reports whether a PDM workspace above a project could include it.
func (a *adapterInventory) pdmMember(root string) bool {
	for dir := root; dir != "."; {
		dir = path.Dir(dir)
		if a.lockWork--; a.lockWork < 0 {
			return true
		}
		parent := path.Join(dir, "pyproject.toml")
		if !a.has(parent) {
			continue
		}
		workspace := a.pythonProject(parent)
		if !workspace.pdmWorkspace {
			continue
		}
		if len(workspace.pdmMembers) == 0 || a.lockWork < len(workspace.pdmMembers) {
			return true
		}
		a.lockWork -= len(workspace.pdmMembers)
		relative, _ := relativeUnder(dir, root)
		for _, pattern := range workspace.pdmMembers {
			ok, err := declarations.MatchPattern(pattern, relative)
			if ok || err != nil || strings.ContainsAny(pattern, "[]:") {
				return true
			}
		}
	}
	return false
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

// pipfile is what one Pipfile shows. Pipenv can write Pipfile.lock, pylock.toml
// or both.
type pipfile struct {
	needs             dependencyFact
	usual, pylock     bool
	name              string // The configured pylock file.
	uncertain, unread bool
}

func (a *adapterInventory) readPipfile(name string) pipfile {
	p := pipfile{usual: true}
	text, ok := a.text(name)
	doc, err := declarations.ValidateTOML([]byte(text))
	if !ok || err != nil {
		p.unread = true
		return p
	}
	settings, _ := doc["pipenv"].(map[string]any)
	format, present := settings["lock_format"]
	use, used := settings["use_pylock"]
	switch {
	case format == "pipfile":
	case format == "both", !present && use == true:
		p.pylock = true
	case format == "pylock":
		p.usual, p.pylock = false, true
	default:
		p.uncertain = present || used && use != false
	}
	if value, named := settings["pylock_name"]; named && p.pylock {
		label, _ := value.(string)
		p.name = "pylock." + label + ".toml"
		if !resolutionrules.Pylock(p.name) || strings.ContainsAny(label, `/\`) || lockfiles.SensitiveLockPath(p.name) {
			p.name, p.uncertain = "", true
		}
	}
	p.needs = keyFact(doc, nil, "packages", "dev-packages")
	for table := range doc {
		switch table {
		case "source", "packages", "dev-packages", "requires", "scripts", "pipenv", "pipfile":
		default:
			// Any other table is a custom package category.
			p.needs = widen(p.needs, dependenciesUnknown)
		}
	}
	return p
}

func (a *adapterInventory) pipenvLock(p *adapterPlan, name string) lockEvidence {
	e := lockEvidence{manager: "pipenv", support: ecosystems.Default}
	root, config := p.unit.Root, a.readPipfile(name)
	if config.unread {
		e.question("lockfile_settings_uninspected")
	}
	if config.uncertain {
		e.question("lockfile_settings_unresolved")
	}
	// Without a configured name, Pipenv reuses a named file when it is the only
	// one.
	standard := path.Join(root, "pylock.toml")
	_, plain := a.shared[standard]
	others := a.pylocks[root]
	switch {
	case config.name != "":
		standard = path.Join(root, config.name)
	case !plain && len(others) == 1:
		standard = path.Join(root, others[0])
	case !plain && len(others) > 1 && config.pylock:
		e.question("lockfile_settings_unresolved")
	}
	usual := path.Join(root, "Pipfile.lock")
	slot := lockSlot{needs: config.needs, expected: []string{usual}}
	if config.usual && p.inputs[usual] != nil {
		e.see(&slot, a.files[usual])
	}
	_, exists := a.shared[standard]
	switch {
	case config.pylock:
		if exists && a.adopt(p, standard, "environment-input") {
			e.see(&slot, a.files[standard])
		}
	case exists && len(slot.observed) == 0:
		// Pipenv reads it, but another tool could have written it.
		e.doubt("other_manager_lockfile")
	}
	if config.usual && config.pylock && !config.uncertain {
		slot.expected = append(slot.expected, standard)
	}
	if !config.usual {
		slot.expected = []string{standard}
		if p.inputs[usual] != nil && len(slot.observed) == 0 {
			// Releases without this setting still write the usual file.
			e.doubt("lockfile_location_configured")
		}
	}
	e.slots = []lockSlot{slot}
	return e
}

var (
	rubyGem = regexp.MustCompile(`(?m)^\s*(gem\s*\(?\s*["']|gemspec\b)`)
	// A plain statement applies to every install. Inside a block or with a
	// trailing condition it might not.
	bundlerNoLock     = regexp.MustCompile(`^lockfile\s*\(?\s*false\s*\)?\s*$`)
	bundlerLock       = regexp.MustCompile(`(?m)^lockfile\b.*$`)
	bundlerNestedLock = regexp.MustCompile(`(?m)^[ \t]+lockfile\b`)
)

func (a *adapterInventory) rubyLock(p *adapterPlan) lockEvidence {
	name := p.root()
	if path.Ext(name) == ".gemspec" {
		return lockEvidence{manager: "rubygems", support: ecosystems.None}
	}
	e := lockEvidence{manager: "bundler", support: ecosystems.Default}
	needs := dependenciesUnknown
	for input, roles := range p.inputs {
		text, ok := a.text(input)
		if !ok || !roles["manifest-or-gemspec"] || path.Ext(input) == ".gemspec" {
			continue
		}
		code := ecosystems.Ruby.Scan([]byte(text))
		needs = widen(needs, codeFact(code, rubyGem, nil))
		switch {
		case code.Find(bundlerNestedLock, nil), code.Find(bundlerLock, func(statement []byte) bool { return !bundlerNoLock.Match(statement) }):
			e.question("lockfile_location_configured")
		case code.Find(bundlerLock, nil):
			e.disable()
		}
	}
	lock := "Gemfile.lock"
	if path.Base(name) == "gems.rb" {
		lock = "gems.locked"
	}
	e.slots = []lockSlot{a.slot(p, &e, p.unit.Root, needs, lock)}
	return e
}

func (a *adapterInventory) pubLock(p *adapterPlan) lockEvidence {
	e := lockEvidence{manager: "pub", support: ecosystems.Default}
	needs := dependenciesNone
	for _, m := range p.unit.Members {
		fact := dependenciesUnknown
		if doc, ok := a.yamlMapping(m); ok && doc != nil {
			// An empty constraint means any version.
			fact = entryFact(doc, func(v any) bool { return v == nil || isEntry(v) }, nil, "dependencies", "dev_dependencies")
		}
		needs = widen(needs, fact)
	}
	e.slots = []lockSlot{a.slot(p, &e, p.unit.Root, needs, "pubspec.lock")}
	doc, _ := a.yamlMapping(p.root())
	if doc["resolution"] == "workspace" {
		// Whatever its own workspace field says, this package is a member.
		e.doubt("ancestor_workspace_uninspected")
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
		needs = codeFact(ecosystems.Swift.Scan([]byte(text)), swiftRemotePackage, nil)
	}
	e.slots = []lockSlot{a.slot(p, &e, p.unit.Root, needs, "Package.resolved")}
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

// A version requirement or a remote source makes a tuple a dependency. Other
// tuples, such as {:ok, "text"}, look alike, and a path needs no lock entry.
var (
	mixPackage  = regexp.MustCompile(`\{\s*:[a-z][A-Za-z0-9_]*\s*,\s*("\s*(~>|[<>=!]=?)?\s*[0-9]|\[?\s*(git|github|hex|organization)\s*:)`)
	mixLockfile = regexp.MustCompile(`\blockfile:|:lockfile\b`)
)

func (a *adapterInventory) mixLock(p *adapterPlan) lockEvidence {
	name := p.root()
	e := lockEvidence{manager: "mix", support: ecosystems.Default}
	text, ok := a.text(name)
	needs := dependenciesUnknown
	if ok {
		code := ecosystems.Elixir.Scan([]byte(text))
		needs = codeFact(code, mixPackage, nil)
		if code.Find(mixLockfile, nil) {
			e.question("lockfile_location_configured")
		}
	}
	e.slots = []lockSlot{a.slot(p, &e, p.unit.Root, needs, "mix.lock")}
	if a.above("mix", p.unit.Root, func(dir string) bool { return a.has(path.Join(dir, "mix.exs")) }) {
		e.doubt("ancestor_project")
	}
	return e
}

var (
	terraformBackend  = regexp.MustCompile(`(?m)^\s*(backend\s+"|cloud\s*\{)`)
	terraformProvider = regexp.MustCompile(`(?m)^\s*(provider\s+"|(resource|data|ephemeral)\s+"[a-z0-9-]+_[a-z0-9_]*"|required_providers\s*\{\s*[A-Za-z_"])`)
	terraformBuiltin  = regexp.MustCompile(`^(resource|data)\s+"terraform_(data|remote_state)"`)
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
		code := ecosystems.HCL.Scan([]byte(text))
		needs = widen(needs, codeFact(code, terraformProvider, func(block []byte) bool { return !terraformBuiltin.Match(block) }))
		root = root || code.Find(terraformBackend, nil)
	}
	e.slots = []lockSlot{a.slot(p, &e, p.unit.Root, needs, ".terraform.lock.hcl")}
	if !root {
		e.doubt("root_module_unconfirmed")
	}
	return e
}

// helmFields name a chart in a list of dependencies.
var helmFields = []string{"name"}

func (a *adapterInventory) helmLock(p *adapterPlan) lockEvidence {
	e := lockEvidence{manager: "helm", support: ecosystems.Default}
	root := p.unit.Root
	chart, ok := a.yamlMapping(path.Join(root, "Chart.yaml"))
	needs := dependenciesUnknown
	if ok {
		needs = keyFact(chart, helmFields, "dependencies")
	}
	lock := "Chart.lock"
	if version, _ := chart["apiVersion"].(string); version == "v1" {
		// Helm 2 charts list dependencies in a second file.
		requirements, readable := a.yamlMapping(path.Join(root, "requirements.yaml"))
		lock, needs = "requirements.lock", dependenciesUnknown
		if readable {
			needs = keyFact(requirements, helmFields, "dependencies")
		}
		a.adopt(p, path.Join(root, lock), "lockfile")
	}
	e.slots = []lockSlot{a.slot(p, &e, root, needs, lock, "Chart.lock", "requirements.lock")}
	return e
}

func (a *adapterInventory) dbtLock(p *adapterPlan) lockEvidence {
	e := lockEvidence{manager: "dbt", support: ecosystems.Default}
	needs := dependenciesNone
	for _, base := range []string{"packages.yml", "dependencies.yml"} {
		fact := dependenciesUnknown
		if doc, ok := a.yamlMapping(path.Join(p.unit.Root, base)); ok {
			fact = keyFact(doc, []string{"package", "git", "local", "tarball", "private"}, "packages")
		}
		needs = widen(needs, fact)
	}
	e.slots = []lockSlot{a.slot(p, &e, p.unit.Root, needs, "package-lock.yml")}
	return e
}

// evaluateNuGet applies the lockfile module's static evaluation to every
// selected project, so that both reports name the same lockfile.
func (a *adapterInventory) evaluateNuGet(projects []string) {
	// Every project evaluates the files that it shares with others, and each
	// element is cheap. Projects beyond the allowance stay unresolved.
	work := a.limits.Work * nugetStepsPerWork
	src := lockfiles.NuGetSource{Files: make(map[string]lockfiles.NuGetFile, len(a.shared)), Complete: !a.limits.SourceIncomplete, Work: &work,
		Listed: func(name string) bool { return AdapterGroup(name) != "" || IsGradleInput(name) }}
	for _, group := range []string{"nuget", "unrecognized", "catalog"} {
		if _, omitted := a.limits.Omitted[group]; omitted {
			src.Complete = false
		}
	}
	for name, f := range a.shared {
		if own, ok := a.files[name]; ok {
			f = own
		}
		src.Files[name] = lockfiles.NuGetFile{Data: f.Data, Unread: f.Status != "complete" && f.Status != "nonregular", NonRegular: f.Status == "nonregular"}
	}
	// The files are in memory, so only a future change of the evaluation could
	// fail. Every project then keeps an unresolved answer.
	projectsByPath, err := lockfiles.EvaluateNuGet(context.Background(), src, projects)
	if err != nil {
		a.nugetReason = "lockfile_settings_uninspected"
		return
	}
	a.nuget, a.nugetReason = projectsByPath, "adapter_limit"
}

// listsOwnVersions reports whether packages.config applies to this project. A
// unit also has the inputs of the projects that it references.
func listsOwnVersions(p *adapterPlan, name string) bool {
	own := append(legacyPackageConfigs(name), path.Join(path.Dir(name), "packages.config"))
	for target, roles := range p.inputs {
		if roles["legacy-packages"] && slices.ContainsFunc(own, func(config string) bool { return strings.EqualFold(target, config) }) {
			return true
		}
	}
	return false
}

func (a *adapterInventory) nugetLock(p *adapterPlan) lockEvidence {
	name := p.root()
	e := lockEvidence{manager: "nuget", support: ecosystems.OptIn}
	project, evaluated := a.nuget[name]
	if !evaluated {
		e.doubt(a.nugetReason)
		e.slots = []lockSlot{{}}
		return e
	}
	if !project.Packages && !project.PackagesUnknown && project.LockPath == "" && listsOwnVersions(p, name) {
		return lockEvidence{manager: "nuget", support: ecosystems.None, notes: []string{"packages_config_lists_versions"}}
	}
	slot := lockSlot{needs: dependenciesNone, expected: project.Paths}
	switch {
	case project.Packages:
		slot.needs = dependenciesDeclared
	case project.PackagesUnknown:
		slot.needs = dependenciesUnknown
	}
	if project.LockPath != "" && a.adopt(p, project.LockPath, "lockfile") {
		e.see(&slot, a.files[project.LockPath])
		if project.State != lockObserved {
			// Another project could write the same file.
			e.remark("lockfile_association_unresolved")
		}
	} else if project.State == lockIndeterminate {
		switch {
		case project.Unread:
			e.doubt("lockfile_settings_uninspected")
		case strings.HasPrefix(project.Reason, "nuget-custom-lock-path"), project.Reason == "nuget-lock-path-conditional":
			e.doubt("lockfile_location_configured")
		case project.Reason == "nuget-msbuild-input-unmodeled", project.Reason == "nuget-project-config-unresolved":
			e.doubt("lockfile_settings_unresolved")
		default:
			e.doubt("lockfile_association_unresolved")
		}
	}
	switch {
	case project.LockingUnresolved:
		e.note("locking_unresolved")
	case project.LockingEnabled:
		e.note("locking_enabled")
	default:
		e.note("locking_not_enabled")
	}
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
	observed := map[string]*lockSlot{}
	for _, in := range u.Inputs {
		dir := path.Dir(in.Path)
		switch {
		case isLegacyGradleLock(in.Path):
			dir = path.Dir(path.Dir(dir))
		case path.Base(in.Path) != "gradle.lockfile":
			continue
		}
		if observed[dir] == nil {
			observed[dir] = &lockSlot{}
		}
		f := files[in.Path]
		f.Path = in.Path
		e.see(observed[dir], f)
	}
	enabled, unsure, off := false, false, false
	for _, in := range u.Inputs {
		if !slices.Contains(in.Roles, "settings") && !slices.Contains(in.Roles, "build-script") {
			continue
		}
		f := files[in.Path]
		if f.Status != "complete" {
			e.doubt("build_logic_uninspected")
			continue
		}
		l := gradleLocking(in.Path, f.Data)
		enabled, unsure, off = enabled || l.enabled, unsure || l.unsure, off || l.off
		if l.moved {
			e.question("lockfile_location_configured")
		}
		if l.external {
			e.doubt("build_logic_uninspected")
		}
	}
	// Convention code can turn locking on or move the lockfile.
	if included || slices.Contains(u.ReasonCodes, "gradle_buildsrc_uninspected") {
		e.doubt("build_logic_uninspected")
	}
	switch {
	case enabled && !off:
		e.note("locking_enabled")
	case enabled, unsure:
		e.note("locking_unresolved")
	default:
		e.note("locking_not_enabled")
	}
	for _, m := range u.Members {
		if !gradleBuild(m) {
			continue
		}
		dir := path.Dir(m)
		slot := lockSlot{expected: []string{path.Join(dir, "gradle.lockfile")}}
		if own := observed[dir]; own != nil {
			slot.observed, slot.doubts = own.observed, own.doubts
			delete(observed, dir)
		}
		if declared[m] {
			slot.needs = dependenciesDeclared
		}
		e.slots = append(e.slots, slot)
	}
	// A project without a build script of its own can still be locked.
	for _, own := range observed {
		e.slots = append(e.slots, *own)
	}
	if len(e.slots) == 0 {
		e.slots = []lockSlot{{expected: []string{path.Join(u.Root, "gradle.lockfile")}}}
	}
	if slices.Contains(u.ReasonCodes, "competing_roots") {
		e.doubt("competing_roots")
	}
	if vendored(u.Root) {
		e.doubt("vendored_source")
	}
	return e.observation()
}

// gradleLocks is what one script says about dependency locking.
type gradleLocks struct {
	enabled bool
	// unsure means that a call exists but might not run.
	unsure bool
	// off means that a call turns locking off for some configurations.
	off bool
	// moved means that the script names another lockfile.
	moved bool
	// external means that other build logic can decide.
	external bool
}

// gradleLocking looks for lock settings outside comments and strings. Only the
// calls that activate locking for configurations turn it on. The block alone,
// or a lock mode, does not. Neither does a variable of the same name.
func gradleLocking(name string, data []byte) (l gradleLocks) {
	text := string(data)
	if !strings.Contains(text, "ependencyLocking") && !strings.Contains(text, "lockAllConfigurations") && !strings.Contains(text, "apply") && !strings.Contains(text, "dependency-lock") {
		return l
	}
	tokens, ok := gradlelexer.Script(data, strings.HasSuffix(name, ".kts"))
	if !ok {
		l.external = true
		return l
	}
	value := func(i int) string {
		if i < 0 || i >= len(tokens) || tokens[i].Literal {
			return ""
		}
		return tokens[i].Value
	}
	named, bare, variable := false, false, false
	// The open blocks, and how many of them configure dependency locking.
	var blocks []gradleBlock
	locking := 0
	// The depth of an open buildscript block. Locking there is for plugins.
	plugins := 0
	inside := func() gradleBlock {
		if len(blocks) == 0 {
			return gradleProject
		}
		return blocks[len(blocks)-1]
	}
	runs := func(at int) bool {
		_, deferred := gradleStatement(tokens, at)
		return inside() != gradleOther && !deferred
	}
	for i, t := range tokens {
		if t.Literal {
			// A third-party plugin writes its own files. Its ID follows id,
			// plugin: or classpath, perhaps with an opening bracket.
			if strings.Contains(t.Value, "dependency-lock") {
				for back := 1; back <= 3; back++ {
					switch value(i - back) {
					case "id", "plugin", "classpath":
						l.external = true
					}
				}
			}
			continue
		}
		switch t.Value {
		case "{":
			block := gradleOther
			if start, deferred := gradleStatement(tokens, i); !deferred {
				block = openGradleBlock(inside(), tokens[start:i])
			}
			if blocks = append(blocks, block); block == gradleLockingBlock {
				locking++
			}
			if plugins == 0 && value(i-1) == "buildscript" {
				plugins = len(blocks)
			}
		case "}":
			if len(blocks) > 0 {
				if inside() == gradleLockingBlock {
					locking--
				}
				blocks = blocks[:len(blocks)-1]
			}
			if len(blocks) < plugins {
				plugins = 0
			}
		case "dependencyLocking", "getDependencyLocking":
			named = true
		case "activateDependencyLocking", "lockAllConfigurations":
			switch {
			case plugins > 0:
			case value(i+1) == "(" && runs(i):
				l.enabled = true
			case value(i+1) == "(", value(i-1) == ":":
				l.unsure = true
			}
		case "deactivateDependencyLocking", "unlockAllConfigurations":
			l.off = l.off || plugins == 0
		case "lockFile", "setLockFile":
			// A variable can have the same name. Then only the property of
			// another object or a use inside the block is the setting.
			if gradleVariable(tokens, i) {
				variable = true
			} else if value(i-1) == "." || locking > 0 {
				l.moved = true
			} else {
				bare = true
			}
		case "from":
			// apply from: "file", apply(from = "file") and apply { from("file") }
			// load another script.
			next := value(i + 1)
			l.external = l.external || next == ":" || next == "=" || value(i-1) == "apply" || value(i-2) == "apply"
		}
	}
	l.moved = (named || l.enabled || l.unsure) && (l.moved || bare && !variable)
	return l
}

// gradleVariable reports whether a name is declared here, as in def lockFile or
// File lockFile.
func gradleVariable(tokens []gradlelexer.ScriptToken, at int) bool {
	if at == 0 || tokens[at-1].Literal || tokens[at-1].Line != tokens[at].Line {
		return false
	}
	switch before := tokens[at-1].Value; before {
	case "def", "val", "var", "final":
		return true
	default:
		return before != "" && before[0] >= 'A' && before[0] <= 'Z'
	}
}

// gradleBlock is what the code inside a brace configures. Only a few blocks are
// known to run in every build. Any other one might not.
type gradleBlock uint8

const (
	gradleOther gradleBlock = iota
	gradleProject
	gradleConfigurations // The container.
	gradleConfiguration  // Its members.
	gradleStrategy
	gradleLockingBlock
)

// openGradleBlock classifies a block by the text in front of its brace.
func openGradleBlock(outer gradleBlock, header []gradlelexer.ScriptToken) gradleBlock {
	// One word for each token, with "()" for a whole argument list or closure.
	var words []string
	depth := 0
	for _, t := range header {
		switch {
		case !t.Literal && (t.Value == ")" || t.Value == "]" || t.Value == "}"):
			depth--
			continue
		case depth > 0 && (t.Literal || t.Value != "(" && t.Value != "[" && t.Value != "{"):
			if !t.Literal && t.Value == "tasks" {
				return gradleOther
			}
			continue
		case !t.Literal && (t.Value == "(" || t.Value == "{"):
			if depth++; depth == 1 {
				words = append(words, "()")
			}
			continue
		case t.Literal || t.Value == "[":
			words = append(words, `""`)
		default:
			words = append(words, t.Value)
		}
		if !t.Literal && t.Value == "[" {
			depth++
		}
	}
	for len(words) > 2 && (words[0] == "project" || words[0] == "rootProject" || words[0] == "this" || words[0] == "gradle") && words[1] == "." {
		words = words[2:]
	}
	if outer == gradleOther || len(words) == 0 {
		return gradleOther
	}
	if n := len(words); n > 2 && words[n-1] == "resolutionStrategy" && words[n-2] == "." {
		if outer == gradleConfiguration && n == 3 || openGradleWords(outer, words[:n-2]) == gradleConfiguration {
			return gradleStrategy
		}
		return gradleOther
	}
	return openGradleWords(outer, words)
}

func openGradleWords(outer gradleBlock, words []string) gradleBlock {
	first, call := words[0], len(words) == 2 && words[1] == "()"
	switch outer {
	case gradleProject:
		switch first {
		case "allprojects", "subprojects", "afterEvaluate", "buildscript":
			if len(words) == 1 {
				return gradleProject
			}
		case "configure", "project":
			if call {
				return gradleProject
			}
		case "dependencyLocking":
			if len(words) == 1 {
				return gradleLockingBlock
			}
		case "getDependencyLocking":
			if call {
				return gradleLockingBlock
			}
		case "configurations":
			if len(words) == 1 {
				return gradleConfigurations
			}
			if len(words) > 2 && words[1] == "." {
				return openGradleWords(gradleConfigurations, words[2:])
			}
		}
	case gradleConfigurations:
		switch first {
		case "named", "getByName", "maybeCreate", "create":
			if call {
				return gradleConfiguration
			}
		case "matching", "withType":
			// A live view of the container.
			if len(words) > 3 && words[1] == "()" && words[2] == "." {
				return openGradleWords(outer, words[3:])
			}
		case "find", "findAll", "findByName", "any", "every", "collect", "register", "removeIf", "whenObjectAdded", "whenObjectRemoved", "addRule", "with", "run", "apply", "also", "let":
		default:
			// The name of a configuration, all, each or configureEach.
			if len(words) == 1 {
				return gradleConfiguration
			}
		}
	case gradleConfiguration:
		if first == "resolutionStrategy" && len(words) == 1 {
			return gradleStrategy
		}
	}
	return gradleOther
}

// gradleStatement returns the start of the statement that leads to a token. It
// is deferred when it can stop the code behind it from running, because it is a
// condition, a loop, a definition or a task.
func gradleStatement(tokens []gradlelexer.ScriptToken, at int) (start int, deferred bool) {
	depth, line, i := 0, tokens[at].Line, at-1
	word := func(i int) string {
		if i < 0 || tokens[i].Literal {
			return ""
		}
		return tokens[i].Value
	}
	for ; i >= 0 && i >= at-256; i-- {
		t := tokens[i]
		if depth == 0 && t.Line != line {
			// A brace on its own line belongs to the line before it, and so does
			// the single statement of an unbraced condition.
			if next := tokens[i+1]; next.Literal || next.Value != "{" && next.Value != "." {
				if word(i) == "else" {
					return i + 1, true
				}
				if word(i) != ")" {
					return i + 1, false
				}
				end := i
				for open := 0; i >= at-256; i-- {
					if word(i) == ")" {
						open++
					} else if word(i) == "(" {
						if open--; open == 0 {
							break
						}
					}
				}
				return end + 1, i < at-256 || slices.Contains([]string{"if", "while", "for"}, word(i-1))
			}
		}
		line = t.Line
		if t.Literal {
			continue
		}
		if t.Value == "}" && (depth > 0 || word(i+1) == ".") {
			depth++ // A closure in the middle of a chain.
			continue
		}
		if t.Value == "{" && depth > 0 {
			depth--
			continue
		}
		switch t.Value {
		case ")", "]":
			depth++
		case "(", "[":
			if depth == 0 {
				return i + 1, false // The code is an argument, for example of configure.
			}
			depth--
		case "{", "}", ";":
			if depth == 0 {
				return i + 1, false
			}
		case "if", "else", "for", "while", "when", "switch", "case", "try", "catch", "finally", "return", "def", "fun", "val", "var", "void", "class",
			"interface", "object", "static", "private", "public", "protected", "=", "?", "&", "|", "!", "task", "register", "doFirst", "doLast", "onlyIf",
			"withId", "withPlugin", "withType", "tasks", "<dynamic>":
			if depth == 0 {
				return i + 1, true
			}
		}
	}
	return i + 1, i >= 0 // The statement is too long to tell.
}

// questionGradleGaps withdraws a missing lockfile when the members of a build
// are not all known and a lockfile below it has no owner.
func questionGradleGaps(units []Unit, unowned map[string]bool) {
	byRoot := map[string][]int{}
	for i := range units {
		byRoot[units[i].Root] = append(byRoot[units[i].Root], i)
	}
	for name := range unowned {
		dir := path.Dir(name)
		switch {
		case isLegacyGradleLock(name):
			dir = path.Dir(path.Dir(dir))
		case path.Base(name) != "gradle.lockfile":
			continue
		}
		for ; len(byRoot[dir]) == 0 && dir != "."; dir = path.Dir(dir) {
		}
		for _, i := range byRoot[dir] {
			if units[i].Coverage.LocalMembership != "complete" && units[i].Lockfile != nil && units[i].Lockfile.State == lockMissing {
				qualifyLockfile(&units[i], "lockfile_association_unresolved")
			}
		}
	}
}

// JoinLockfiles compares this observation with the lockfile module, which also
// reads the lockfiles of npm and NuGet projects. Where they differ, the more
// cautious answer wins.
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
		if c == nil || c.Ecosystem != u.Ecosystem || c.AssociationState == "unsupported" {
			continue
		}
		agree := c.AssociationState == l.State
		if agree && l.State == lockObserved {
			agree = slices.Contains(l.Paths, c.LockfilePath)
		}
		if agree || l.State != lockObserved && l.State != lockMissing {
			continue
		}
		if l.State == lockMissing {
			l.State = lockIndeterminate
		}
		l.Reasons = unique(append(l.Reasons, "lockfile_association_unresolved"))
	}
}
