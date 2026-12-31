// Package ecosystems is the catalog of package managers that dircue recognizes.
//
// One table drives file recognition, lockfile rules and the generated support
// documentation. Entries marked Dedicated have their own ownership rules in the
// resolution package. The others share one bounded reader.
package ecosystems

import (
	"path"
	"regexp"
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
// the manifest name and {stem} is that name without its extension. A single *
// matches within one path segment.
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
	// File sits beside the manifest. An empty name is the manifest itself.
	File  string
	Match *regexp.Regexp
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
	// Open means dependencies can also be declared outside Keys, so an empty
	// result does not prove that there are none.
	Open bool
	// Declares matches one line that declares a dependency.
	Declares *regexp.Regexp
	Comment  string
	// Block lists comment or string openers that hide lines from the reader.
	Block []string
	// Remote limits Keys to values that name a published package.
	Remote *regexp.Regexp
	// Settings can turn the lockfile off or move it.
	Settings []Setting
	// Unless names managers that can own the same project instead.
	Unless []string
	// Confirm must match before an ambiguous file name counts as a manifest.
	Confirm *regexp.Regexp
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

// generic is locks for names that other tools also use.
func generic(expected string, others ...string) []Lock {
	out := locks(expected, others...)
	for i := range out {
		out[i].Generic = true
	}
	return out
}

func line(pattern string) *regexp.Regexp { return regexp.MustCompile(pattern) }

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

// placeholders turns a lock template into a file name pattern.
var placeholders = strings.NewReplacer("{file}", "*", "{stem}", "*")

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
			x.add(entry{m, role, path.Join(dir, placeholders.Replace(l.Path))})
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
	prefix, _, wild := strings.Cut(base, "*")
	switch {
	case !wild:
		x.base[base] = append(x.base[base], e)
	case prefix == "":
		x.ext[path.Ext(base)] = append(x.ext[path.Ext(base)], e)
	default:
		x.prefix[prefix] = append(x.prefix[prefix], e)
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

func matchSegment(pattern, name string) bool {
	prefix, suffix, wild := strings.Cut(pattern, "*")
	if !wild {
		return pattern == name
	}
	return len(name) > len(prefix)+len(suffix) && strings.HasPrefix(name, prefix) && strings.HasSuffix(name, suffix)
}

// ByID returns the manager with this ID, or nil.
func ByID(id string) *Manager { return catalog.byID[id] }

// LockPath expands a lock pattern for one manifest. The result can still
// contain a * when the exact name depends on the environment.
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

// LooksLikeLock reports whether a name follows a common lockfile convention.
// It finds lockfiles of package managers that the catalog does not list.
func LooksLikeLock(name string) bool {
	base := path.Base(name)
	if !strings.Contains(base, "lock") && !strings.Contains(base, "Lock") && !strings.Contains(base, "LOCK") {
		return false
	}
	base = strings.ToLower(base)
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
