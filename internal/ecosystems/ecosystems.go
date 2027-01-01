// Package ecosystems is the catalog of package managers that dircue recognizes.
//
// One table drives file recognition, lockfile rules and the generated support
// documentation. Entries marked Dedicated have their own ownership rules in the
// resolution package. The others share one bounded reader.
package ecosystems

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// Support describes how a package manager treats lockfiles.
type Support string

const (
	// Default means normal use writes a lockfile.
	Default Support = "default"
	// OptIn means the project or an extra command has to ask for one.
	OptIn Support = "opt_in"
	// None means the package manager has no lockfile of its own.
	None Support = "none"
	// Unknown means the evidence does not identify the package manager.
	Unknown Support = "unknown"
)

// Format selects how a manifest is read. Program formats are never evaluated:
// a matching line can show that a dependency is declared, but the absence of
// one proves nothing.
type Format string

const (
	JSON    Format = "json"
	JSONC   Format = "jsonc"
	TOML    Format = "toml"
	YAML    Format = "yaml"
	Lines   Format = "lines"
	Program Format = "program"
)

// Lock names one lockfile relative to the directory of the manifest. {file} is
// the manifest name and {stem} is that name without its extension. A * matches
// within one path segment and a # matches digits.
type Lock struct {
	Path string
	// Expected marks the name that current versions write.
	Expected bool
	// Generic names only count beside a manifest of the same manager.
	Generic bool
	// Partial lockfiles cover only some dependencies, so they never stand in
	// for the main one.
	Partial bool
}

// Setting is a committed option that changes where the lockfile is written.
type Setting struct {
	// Key is a top-level field of a structured manifest. The value false turns
	// the lockfile off. A string, or the path field of an object, moves it.
	Key string
	// File sits beside the manifest. An empty name is the manifest itself. Match
	// or Applies finds the setting in its text.
	File    string
	Match   *regexp.Regexp
	Applies func(text string) bool
	// Off means that the manager writes no lockfile. Otherwise the lockfile
	// has another name or location.
	Off bool
}

// Manager describes one package manager.
type Manager struct {
	ID, Name string
	// Ecosystem is the resolution unit ecosystem. It equals ID unless several
	// managers share one ecosystem, as uv and Poetry share python.
	Ecosystem string
	Languages []string
	// Manifests are base names, "*.ext" suffixes or paths ending in a
	// distinctive directory such as "Packages/manifest.json".
	Manifests []string
	Locks     []Lock
	Support   Support
	Dedicated bool

	Format Format
	// Keys are dotted paths to the declared dependencies of a structured
	// manifest. A * segment matches any key. A trailing = expects a string.
	Keys []string
	// Fields name the package of a list entry that is an object. Without them
	// only plain strings count.
	Fields []string
	// Declared replaces Keys when a field alone does not show a dependency. The
	// second result means that the document cannot declare one elsewhere.
	Declared func(doc map[string]any) (found, whole bool)
	// Templated means that {{ }} can change the structure of the manifest.
	Templated bool
	// Open means dependencies can also be declared outside Keys, so an empty
	// result does not prove that there are none.
	Open bool
	// Declares matches text that names at least one dependency. An empty list is
	// not a match, and neither is a requirement on the language itself.
	Declares *regexp.Regexp
	// Syntax tells code from comments and strings. Syntaxes holds exceptions by
	// manifest name.
	Syntax   *Syntax
	Syntaxes map[string]*Syntax
	// Remote limits Keys to values that name a published package.
	Remote *regexp.Regexp
	// Settings can turn the lockfile off or move it.
	Settings []Setting
	// Unless names managers that can own the same project instead.
	Unless []string
	// Other tools use some manifest names too. ConfirmKeys lists the fields of a
	// structured manifest that identify this manager, and ConfirmItems those of
	// the objects in a top-level list. Confirm matches the text of any other
	// format, and of a structured manifest that cannot be parsed.
	ConfirmKeys, ConfirmItems []string
	// ConfirmEntries requires a ConfirmKeys field to list plain names or
	// objects with one of the Fields.
	ConfirmEntries bool
	Confirm        *regexp.Regexp
	// ConfirmBlank accepts a file without any code. An empty WORKSPACE file
	// marks the root of a Bazel workspace.
	ConfirmBlank bool
	// Single means a nested project never shares the lockfile of an ancestor.
	Single bool
	// PerFile gives every manifest its own unit, even within one directory.
	PerFile bool
	// Note is shown in the generated documentation.
	Note string
}

func locks(expected string, others ...string) []Lock {
	out := []Lock{{Path: expected, Expected: true}}
	for _, p := range others {
		out = append(out, Lock{Path: p})
	}
	return out
}

// line compiles a pattern whose ^ and $ match at each line.
func line(pattern string) *regexp.Regexp { return regexp.MustCompile("(?m)" + pattern) }

// In reports whether the text of the settings file has this setting.
func (s Setting) In(text string) bool {
	if s.Applies != nil {
		return s.Applies(text)
	}
	return s.Match.MatchString(text)
}

// Ambiguous reports whether the manager has to confirm a manifest by content.
func (m *Manager) Ambiguous() bool { return m.Confirm != nil || len(m.ConfirmKeys) > 0 }

// SyntaxOf returns the syntax of one manifest.
func (m *Manager) SyntaxOf(name string) *Syntax {
	if s, ok := m.Syntaxes[path.Base(name)]; ok {
		return s
	}
	if m.Syntax == nil {
		return &Syntax{}
	}
	return m.Syntax
}

// Role says why a path was selected.
type Role int

const (
	NoRole Role = iota
	Manifest
	// Lockfile names are distinctive enough to report without a manifest.
	Lockfile
	// Companion lockfiles only matter beside a manifest of the same manager.
	Companion
	// Config files can change the lockfile location.
	Config
)

type entry struct {
	manager *Manager
	role    Role
	pattern string
}

type index struct {
	base   map[string][]entry
	ext    map[string][]entry
	prefix map[string][]entry
	byID   map[string]*Manager
}

var catalog = build(Managers)

// lockPatterns expands a lock template for each manifest name, so that
// "{file}.locked" finds "a.opam.locked" and no other ".locked" file.
func lockPatterns(template string, manifests []string) []string {
	if !strings.Contains(template, "{") {
		return []string{template}
	}
	var out []string
	for _, m := range manifests {
		base := path.Base(m)
		out = append(out, strings.NewReplacer("{file}", base, "{stem}", strings.TrimSuffix(base, path.Ext(base))).Replace(template))
	}
	return out
}

func build(managers []Manager) *index {
	x := &index{base: map[string][]entry{}, ext: map[string][]entry{}, prefix: map[string][]entry{}, byID: map[string]*Manager{}}
	for i := range managers {
		m := &managers[i]
		if m.Ecosystem == "" {
			m.Ecosystem = m.ID
		}
		x.byID[m.ID] = m
		if m.Dedicated {
			continue
		}
		for _, p := range m.Manifests {
			x.add(entry{m, Manifest, p})
		}
		// Lock paths are relative to the manifest. A manifest in a distinctive
		// directory gives its companions the same directory.
		dir := path.Dir(m.Manifests[0])
		for _, l := range m.Locks {
			role := Lockfile
			if l.Generic {
				role = Companion
			}
			for _, pattern := range lockPatterns(l.Path, m.Manifests) {
				x.add(entry{m, role, path.Join(dir, pattern)})
			}
		}
		for _, c := range m.Settings {
			if c.File != "" {
				x.add(entry{m, Config, path.Join(dir, c.File)})
			}
		}
	}
	return x
}

func (x *index) add(e entry) {
	base := path.Base(e.pattern)
	switch wild := strings.IndexAny(base, wildcards); wild {
	case -1:
		x.base[base] = append(x.base[base], e)
	case 0:
		x.ext[path.Ext(base)] = append(x.ext[path.Ext(base)], e)
	default:
		x.prefix[base[:wild]] = append(x.prefix[base[:wild]], e)
	}
}

// Match pairs a manager with the role a file plays for it.
type Match struct {
	Manager *Manager
	Role    Role
}

// Find returns the managers that use a file with this name. The caller still
// has to confirm ambiguous names against the content.
func Find(name string) []Match {
	base := path.Base(name)
	out := collect(nil, catalog.base[base], name)
	if ext := path.Ext(base); ext != "" {
		out = collect(out, catalog.ext[ext], name)
	}
	for prefix, entries := range catalog.prefix {
		if strings.HasPrefix(base, prefix) {
			out = collect(out, entries, name)
		}
	}
	return out
}

func collect(out []Match, entries []entry, name string) []Match {
next:
	for _, e := range entries {
		if !MatchPath(e.pattern, name) {
			continue
		}
		for i := range out {
			if out[i].Manager == e.manager {
				out[i].Role = min(out[i].Role, e.role)
				continue next
			}
		}
		out = append(out, Match{e.manager, e.role})
	}
	return out
}

// MatchPath compares whole trailing segments, so "cue.mod/module.cue" does not
// match "xcue.mod/module.cue".
func MatchPath(pattern, name string) bool {
	for {
		pi, ni := strings.LastIndexByte(pattern, '/'), strings.LastIndexByte(name, '/')
		if !matchSegment(pattern[pi+1:], name[ni+1:]) {
			return false
		}
		if pi < 0 {
			return true
		}
		if ni < 0 {
			return false
		}
		pattern, name = pattern[:pi], name[:ni]
	}
}

// wildcards of a path pattern. * matches any text and # matches digits. Both
// need at least one character.
const wildcards = "*#"

// Wild reports whether the lockfile has more than one possible name. A wildcard
// character in the name of a manifest or a directory is ordinary text.
func (l Lock) Wild() bool { return strings.ContainsAny(l.Path, wildcards) }

func matchSegment(pattern, name string) bool {
	wild := strings.IndexAny(pattern, wildcards)
	if wild < 0 {
		return pattern == name
	}
	if !strings.HasPrefix(name, pattern[:wild]) {
		return false
	}
	rest := pattern[wild+1:]
	for i := wild; i < len(name); i++ {
		if pattern[wild] == '#' && (name[i] < '0' || name[i] > '9') {
			return false
		}
		if matchSegment(rest, name[i+1:]) {
			return true
		}
	}
	return false
}

// ByID returns the manager with this ID, or nil.
func ByID(id string) *Manager { return catalog.byID[id] }

// Known reports whether any manager here forms units of this ecosystem.
func Known(ecosystem string) bool {
	return slices.ContainsFunc(Managers, func(m Manager) bool { return m.Ecosystem == ecosystem })
}

// NamesLock reports whether a path has the name of a lockfile that a manager of
// this ecosystem writes.
func NamesLock(ecosystem, name string) bool {
	return slices.ContainsFunc(Managers, func(m Manager) bool {
		return m.Ecosystem == ecosystem && slices.ContainsFunc(m.Locks, func(l Lock) bool { return MatchPath(l.Path, name) })
	})
}

// LockPath expands a lock pattern for one manifest. The result can still
// contain a wildcard when the exact name depends on the environment.
func LockPath(l Lock, manifest string) string {
	base := path.Base(manifest)
	name := strings.NewReplacer("{file}", base, "{stem}", strings.TrimSuffix(base, path.Ext(base))).Replace(l.Path)
	return path.Join(path.Dir(manifest), name)
}

// RoleOf reports the most specific role any manager gives this name.
func RoleOf(name string) Role {
	role := NoRole
	for _, m := range Find(name) {
		if role == NoRole || m.Role < role {
			role = m.Role
		}
	}
	return role
}

// Uses reports whether the manager with this ID has a manifest of this name.
func Uses(id, name string) bool {
	for _, m := range Find(name) {
		if m.Manager.ID == id && m.Role == Manifest {
			return true
		}
	}
	return false
}

// AmbiguousManifest reports whether a name only counts as a manifest when its
// content confirms it, for every manager that uses the name.
func AmbiguousManifest(name string) bool {
	matches := Find(name)
	for _, m := range matches {
		if m.Role != Manifest || !m.Manager.Ambiguous() {
			return false
		}
	}
	return len(matches) > 0
}

// LooksLikeLock reports whether a name follows a common lockfile convention,
// without regard to case:
//
//	lockfile, *.lock, *.lockfile
//	*-lock.EXT, *.lock.EXT where EXT is json, json5, yaml, yml or toml
//	pnpm-lock.BRANCH.yaml
//
// It finds lockfiles of package managers that the catalog does not list.
func LooksLikeLock(name string) bool {
	base := name[strings.LastIndexByte(name, '/')+1:]
	if !containsLock(base) {
		return false
	}
	base = strings.ToLower(base)
	// pnpm can keep one lockfile for each Git branch.
	if strings.HasPrefix(base, "pnpm-lock.") && strings.HasSuffix(base, ".yaml") && len(base) > len("pnpm-lock..yaml") {
		return true
	}
	for _, ext := range []string{".json", ".json5", ".yaml", ".yml", ".toml"} {
		if stem, ok := strings.CutSuffix(base, ext); ok {
			return len(stem) > len("-lock") && (strings.HasSuffix(stem, "-lock") || strings.HasSuffix(stem, ".lock"))
		}
	}
	for _, ext := range []string{".lock", ".lockfile"} {
		if stem, ok := strings.CutSuffix(base, ext); ok {
			return stem != ""
		}
	}
	return base == "lockfile"
}

func containsLock(s string) bool {
	for i := 0; i+4 <= len(s); i++ {
		if s[i]|0x20 == 'l' && strings.EqualFold(s[i:i+4], "lock") {
			return true
		}
	}
	return false
}
