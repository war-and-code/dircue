package resolution

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/gradlelexer"
	"github.com/war-and-code/dircue/v2/internal/projects"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"github.com/war-and-code/dircue/v2/internal/versiontext"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// IsGradleInput identifies selected Gradle source inputs; no host paths are opened.
func IsGradleInput(p string) bool {
	b := path.Base(p)
	switch b {
	case "settings.gradle", "settings.gradle.kts", "build.gradle", "build.gradle.kts", "gradle.properties":
		return true
	}
	if b == "gradle-wrapper.properties" && path.Base(path.Dir(p)) == "wrapper" && path.Base(path.Dir(path.Dir(p))) == "gradle" {
		return true
	}
	if strings.HasSuffix(b, ".toml") && AdapterGroup(p) == "" {
		return true
	}
	return gradleLockfile(p)
}

// gradleLockfile matches dependency locks for projects, build scripts and
// settings, and the older layout with one file for each configuration.
func gradleLockfile(p string) bool {
	switch path.Base(p) {
	case "gradle.lockfile", "buildscript-gradle.lockfile", "settings-gradle.lockfile":
		return true
	}
	return isLegacyGradleLock(p)
}

func isLegacyGradleLock(p string) bool {
	return strings.HasSuffix(p, ".lockfile") && path.Base(path.Dir(p)) == "dependency-locks" && path.Base(path.Dir(path.Dir(p))) == "gradle"
}
func gradleSettings(p string) bool {
	return resolutionrules.MemberRole("gradle", p) == "settings"
}
func gradleBuild(p string) bool {
	return resolutionrules.MemberRole("gradle", p) == "build-script"
}
func gradleRole(p string) string {
	b := path.Base(p)
	switch {
	case gradleSettings(p):
		return "settings"
	case gradleBuild(p):
		return "build-script"
	case b == "gradle.properties":
		return "properties"
	case b == "gradle-wrapper.properties":
		return "wrapper-properties"
	case strings.HasSuffix(b, ".versions.toml"):
		return "version-catalog"
	default:
		return "dependency-lock"
	}
}

var gradleAliasSeparators = strings.NewReplacer("-", ".", "_", ".")
var gradleConfigName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
var gradleCoordinate = regexp.MustCompile(`^[A-Za-z0-9_.-]+:[A-Za-z0-9_.-]+(?::[A-Za-z0-9_.+\-]+)?$`)

// Only top-level settings and a direct pluginManagement block can supply
// literal composite paths. Never infer composite ownership from nested calls.
type settingsScope struct {
	depth            int
	pluginManagement bool
}

func (s *settingsScope) visit(tokens []gradlelexer.ScriptToken, i int) {
	switch tokens[i].Value {
	case "{", "(", "[":
		s.depth++
	case "}", ")", "]":
		s.depth--
		if s.depth == 0 {
			s.pluginManagement = false
		}
	case "pluginManagement":
		if s.depth == 0 && i+1 < len(tokens) && !tokens[i+1].Literal && tokens[i+1].Value == "{" && (i == 0 || tokens[i-1].Value != ".") {
			s.pluginManagement = true
		}
	}
}

func (s settingsScope) composite(root string, tokens []gradlelexer.ScriptToken, i int) string {
	if s.depth != 0 && !(s.depth == 1 && s.pluginManagement) || i > 0 && tokens[i-1].Value == "." {
		return ""
	}
	args := gradleIncludeArgs(tokens, i)
	if len(args) != 1 || !safeGradleRelative(args[0].Value) {
		return ""
	}
	target := path.Join(root, args[0].Value)
	// A nested build can include the repository root. Only file paths
	// derived from the target are used as inputs.
	if target == root || (target != "." && !ValidPath(target)) {
		return ""
	}
	return target
}

// Repository declarations alone do not override catalog entries. Check
// the immediate directives of a top-level dependencyResolutionManagement
// block. The settings scan still sees dynamic logic inside the closures.
func gradleRepositoriesOnly(tokens []gradlelexer.ScriptToken, start int) bool {
	g := gradleRules{tokens: tokens}
	if !g.is(start+1, "{") || !standaloneGradleBlock(tokens, start) {
		return false
	}
	depth := 0
	for i := start + 2; i < len(tokens); i++ {
		switch {
		case g.is(i, "}"):
			if depth == 0 {
				return !g.is(i+1, ".")
			}
			depth--
		case depth > 0:
			if g.is(i, "{") {
				depth++
			}
		case g.is(i, "repositories") && g.is(i+1, "{"):
			i++
			depth++
		case g.is(i, "repositoriesMode"):
			// This selects which repositories apply, not a version.
			n := gradleRepositoriesMode(g, i)
			if n == 0 {
				return false
			}
			i += n - 1
		case !g.is(i, ";"):
			return false
		}
	}
	return false
}

// gradleRepositoriesMode returns the token count of a literal assignment such
// as repositoriesMode.set(RepositoriesMode.PREFER_SETTINGS), or zero.
func gradleRepositoriesMode(g gradleRules, i int) int {
	n, call := 1, false
	switch {
	case g.is(i+1, "="):
		n = 2
	case g.is(i+1, ".") && g.is(i+2, "set") && g.is(i+3, "("):
		n, call = 4, true
	default:
		return 0
	}
	if g.is(i+n, "RepositoriesMode") && g.is(i+n+1, ".") {
		n += 2
	}
	if !g.is(i+n, "PREFER_PROJECT") && !g.is(i+n, "PREFER_SETTINGS") && !g.is(i+n, "FAIL_ON_PROJECT_REPOS") {
		return 0
	}
	n++
	if call {
		if !g.is(i+n, ")") {
			return 0
		}
		n++
	}
	if g.is(i+n, ".") {
		return 0
	}
	return n
}

var compositeFiles = []string{"settings.gradle", "settings.gradle.kts", "build.gradle", "build.gradle.kts", "gradle.properties", "gradle/libs.versions.toml"}

// buildGradle builds bounded source-only candidates without evaluating Gradle.
func buildGradle(files []AdapterFile, limits AdapterLimits) ([]mapdoc.ResolutionUnit, []mapdoc.ResolutionUnassigned, bool) {
	limits = limits.Normalized()
	maxWork := limits.Work
	buildSrcRoots := map[string]bool{}
	for _, f := range files {
		if !strings.Contains(f.Path, "buildSrc") || !ValidPath(f.Path) {
			continue
		}
		for dir := f.Path; dir != "."; dir = path.Dir(dir) {
			if path.Base(dir) == "buildSrc" && (dir != f.Path || f.Status == "directory") {
				buildSrcRoots[path.Dir(dir)] = true
			}
		}
	}
	selected := make([]AdapterFile, 0, min(len(files), limits.MaxFiles))
	for _, f := range files {
		if ValidPath(f.Path) && IsGradleInput(f.Path) {
			selected = append(selected, f)
		}
	}
	files = selected
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	byPath := map[string]AdapterFile{}
	var settings, builds []string
	truncated := len(files) > limits.MaxFiles
	totalBytes := 0
	if truncated {
		files = files[:limits.MaxFiles]
	}
	for _, f := range files {
		if IsAdapterLock(f.Path) {
			if int64(len(f.Data)) > limits.LockfileBytes {
				f.Status = "oversize"
				f.Data = nil
				f.SHA256 = ""
			}
		} else if int64(len(f.Data)+totalBytes) > limits.MaxBytes {
			f.Data = nil
			f.SHA256 = ""
			f.Status = "adapter_limit"
			truncated = true
		} else {
			totalBytes += len(f.Data)
		}
		if prev, ok := byPath[f.Path]; ok {
			if prev.Status == "changed" || prev.SHA256 != f.SHA256 || prev.Status != f.Status || string(prev.Data) != string(f.Data) {
				f.Status = "changed"
				f.SHA256 = ""
				f.Data = nil
			}
		} else {
			if gradleSettings(f.Path) {
				settings = append(settings, f.Path)
			}
			if gradleBuild(f.Path) {
				builds = append(builds, f.Path)
			}
		}
		if f.Status == "" {
			f.Status = "uninspected"
		}
		if f.Status == "complete" && !f.compact {
			digest := ""
			if len(f.Data) <= 1<<20 || IsAdapterLock(f.Path) {
				h := sha256.Sum256(f.Data)
				digest = hex.EncodeToString(h[:])
			}
			if digest == "" || f.SHA256 != digest {
				f.Status = "invalid_digest"
				f.SHA256 = ""
				f.Data = nil
			}
		}
		f.Data = trimBOM(f.Data) // Gradle accepts it. The digest covers the original bytes.
		byPath[f.Path] = f
	}
	// A buildSrc settings file can include standalone composite builds, even
	// when those builds have only a build script and no settings file.
	buildSrcComposites := map[string][]string{}
	compositeRoots := map[string]bool{}
	work := 0
	for _, name := range settings {
		f := byPath[name]
		if path.Base(path.Dir(name)) != "buildSrc" || f.Status != "complete" {
			continue
		}
		tokens, ok := gradlelexer.Script(f.Data, strings.HasSuffix(name, ".kts"))
		if !ok {
			continue
		}
		var scope settingsScope
		for i, tok := range tokens {
			if tok.Literal {
				continue
			}
			scope.visit(tokens, i)
			if tok.Value != "includeBuild" {
				continue
			}
			work++
			if work > maxWork {
				truncated = true
				break
			}
			if target := scope.composite(path.Dir(name), tokens, i); target != "" {
				owner := path.Dir(path.Dir(name))
				buildSrcComposites[owner] = append(buildSrcComposites[owner], target)
				compositeRoots[target] = true
			}
		}
	}
	// buildSrc manifests are inputs of an observed owning build, not separate
	// top-level candidates. Keep their bytes available in byPath.
	ownedBuildSrc := func(name string) bool {
		if !strings.Contains(name, "buildSrc/") {
			return false
		}
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if compositeRoots[dir] {
				return false
			}
			if path.Base(dir) != "buildSrc" {
				// A nested settings file establishes an independent build, including
				// composite builds inside buildSrc. Preserve its unit and members.
				for _, settings := range []string{"settings.gradle", "settings.gradle.kts"} {
					if _, ok := byPath[path.Join(dir, settings)]; ok {
						return false
					}
				}
				continue
			}
			owner := path.Dir(dir)
			for _, base := range []string{"settings.gradle", "settings.gradle.kts", "build.gradle", "build.gradle.kts"} {
				if _, ok := byPath[path.Join(owner, base)]; ok {
					return true
				}
			}
			return false
		}
		return false
	}
	settings = slices.DeleteFunc(settings, ownedBuildSrc)
	builds = slices.DeleteFunc(builds, ownedBuildSrc)
	type candidate struct {
		key, root     string
		members       []string
		reasons       []string
		relationships []Relationship
		composites    []string
		catalogs      []string
		// includesBuild means that the settings name another build, perhaps on
		// a condition or with a computed path.
		includesBuild bool
		// scriptless lists included projects without a build script. Gradle
		// accepts them, and they can have a lockfile.
		scriptless []string
	}
	var candidates []*candidate
	// Flat includes can refer to siblings outside the settings directory.
	flatTargets, flatParents := map[string]bool{}, map[string]bool{}
	buildsByRoot := map[string]int{}
	for _, b := range builds {
		buildsByRoot[path.Dir(b)]++
	}
	settingsByRoot := map[string]int{}
	for _, s := range settings {
		settingsByRoot[path.Dir(s)]++
	}
	scriptlessOwners := map[string]int{}
	for _, s := range settings {
		c := &candidate{key: s, root: path.Dir(s), members: []string{s}}
		candidates = append(candidates, c)
		if settingsByRoot[c.root] > 1 {
			c.reasons = append(c.reasons, "competing_roots")
		}
		if buildsByRoot[c.root] > 1 {
			c.reasons = append(c.reasons, "gradle_member_uninspected")
		}
		for _, b := range []string{path.Join(c.root, "build.gradle"), path.Join(c.root, "build.gradle.kts")} {
			if _, ok := byPath[b]; ok && buildsByRoot[c.root] == 1 {
				c.members = append(c.members, b)
			}
		}
		f := byPath[s]
		if f.Status != "complete" {
			c.reasons = append(c.reasons, "settings_uninspected", "gradle_build_logic_unresolved")
			continue
		}
		tokens, ok := gradlelexer.Script(f.Data, strings.HasSuffix(s, ".kts"))
		if !ok {
			c.reasons = append(c.reasons, "settings_unsupported", "gradle_build_syntax_unsupported")
			continue
		}
		doc := projects.ParseGradleTokens(s, tokens)
		if len(doc.Diagnostics) > 0 {
			c.reasons = append(c.reasons, "settings_unsupported", "gradle_build_syntax_unsupported")
		}

		var scope settingsScope
		included := 0
		c.catalogs = literalCatalogs(c.root, tokens)
		for i, t := range tokens {
			if t.Literal {
				continue
			}
			scope.visit(tokens, i)
			switch t.Value {
			case "pluginManagement":
				c.reasons = append(c.reasons, "settings_build_logic_unresolved")
			case "include":
				args := gradleIncludeArgs(tokens, i)
				if scope.depth != 0 || i > 0 && tokens[i-1].Line == t.Line || len(args) == 0 {
					c.reasons = append(c.reasons, "gradle_member_unresolved")
				} else {
					included += (len(args) + 1) / 2
				}
			case "includeFlat":
				c.reasons = append(c.reasons, "gradle_member_unresolved")
				if c.root == "." {
					// Flat siblings of the selected root lie outside the inventory.
					continue
				}
				parent := path.Dir(c.root)
				args := gradleIncludeArgs(tokens, i)
				if len(args) == 0 {
					flatParents[parent] = true
				}
				for j := 0; j < len(args); j += 2 {
					work++
					if work > maxWork {
						truncated = true
						break
					}
					name := args[j].Value
					if name == "." || name == ".." || strings.ContainsAny(name, "/\\:") {
						flatParents[parent] = true
						break
					}
					dir := path.Join(parent, name)
					if buildsByRoot[dir] != 0 || settingsByRoot[dir] != 0 {
						flatTargets[dir] = true
					}
				}
			case "dependencyResolutionManagement":
				c.reasons = append(c.reasons, "settings_build_logic_unresolved")
				if scope.depth != 0 || !gradleRepositoriesOnly(tokens, i) {
					c.reasons = append(c.reasons, "gradle_build_logic_unresolved")
				}
			case "gradle", "getGradle":
				// The Gradle object can register rules for any project.
				g := gradleRules{tokens: tokens}
				if !g.is(i+1, ".") || !g.is(i+2, "startParameter") && !g.is(i+2, "gradleVersion") {
					c.reasons = append(c.reasons, "settings_build_logic_unresolved", "gradle_build_logic_unresolved")
				}
			case "includeBuild":
				c.includesBuild = true
				if target := scope.composite(c.root, tokens, i); target != "" {
					c.composites = append(c.composites, target)
					compositeRoots[target] = true
				}
				// Composite builds can apply substitutions and settings hooks.
				fallthrough
			case "apply", "plugins", "buildscript", "allprojects", "subprojects", "beforeProject", "afterProject",
				"projectsLoaded", "projectsEvaluated", "settingsEvaluated", "versionCatalogs", "getVersionCatalogs",
				"getDependencyResolutionManagement", "buildFileName", "setBuildFileName", "<dynamic>", "if", "when", "for", "while":
				// Settings logic can change versions in any member build.
				c.reasons = append(c.reasons, "settings_build_logic_unresolved", "gradle_build_logic_unresolved")
			}
		}
		// Another valid call must not mask a declaration the project reader
		// could not interpret as a complete top-level statement.
		if included != len(doc.References) {
			c.reasons = append(c.reasons, "gradle_member_unresolved")
		}
		for _, ref := range doc.References {
			work++
			if work > maxWork {
				truncated = true
				c.reasons = append(c.reasons, "resolution_limit")
				break
			}
			if ref.Kind != "gradle-module" {
				continue
			}
			if ref.Target == "" || ref.State == "unresolved" {
				c.reasons = append(c.reasons, "gradle_member_unresolved")
				continue
			}
			matches := []string{}
			for _, suffix := range []string{"build.gradle", "build.gradle.kts"} {
				b := path.Join(ref.Target, suffix)
				if _, ok := byPath[b]; ok {
					matches = append(matches, b)
				}
			}
			if len(matches) != 1 {
				c.reasons = append(c.reasons, "gradle_member_uninspected")
				if len(matches) == 0 && settingsByRoot[ref.Target] == 0 {
					c.scriptless = append(c.scriptless, ref.Target)
					scriptlessOwners[ref.Target]++
				}
				continue
			}
			c.members = append(c.members, matches[0])
			c.relationships = append(c.relationships, Relationship{From: s, To: matches[0], Kind: "gradle-include", Evidence: s})
		}
	}
	// Flat projects can already be claimed by another settings file.
	// For computed names any immediate sibling is a possible target.
	flatCandidate := func(dir string) bool {
		return flatTargets[dir] || dir != "." && flatParents[path.Dir(dir)]
	}
	uncertainRoots := map[string]bool{}
	claims := map[string][]*candidate{}
	for _, c := range candidates {
		if len(flatTargets) != 0 || len(flatParents) != 0 {
			for _, member := range c.members {
				if flatCandidate(path.Dir(member)) {
					c.reasons = append(c.reasons, "gradle_member_unresolved")
					break
				}
			}
		}
		if len(c.reasons) > 0 {
			uncertainRoots[c.root] = true
		}
		c.members = unique(c.members)
		c.reasons = unique(c.reasons)
		for _, m := range c.members {
			claims[m] = append(claims[m], c)
		}
	}
	var unassigned []mapdoc.ResolutionUnassigned
	for _, b := range builds {
		if buildsByRoot[path.Dir(b)] > 1 {
			unassigned = append(unassigned, Unassigned{Path: b, Reason: "gradle_membership_unresolved"})
			continue
		}
		if len(claims[b]) == 0 {
			uncertain := flatCandidate(path.Dir(b))
			// A literal includeBuild establishes an independent build even
			// when it has no settings script. Stop before its enclosing build.
			for dir := path.Dir(b); !uncertain && len(uncertainRoots) != 0; dir = path.Dir(dir) {
				work++
				if work > maxWork {
					truncated = true
					uncertain = true
					break
				}
				if uncertainRoots[dir] {
					uncertain = true
					break
				}
				if dir == "." || compositeRoots[dir] {
					break
				}
			}
			if uncertain {
				unassigned = append(unassigned, Unassigned{Path: b, Reason: "gradle_membership_unresolved"})
				continue
			}
			c := &candidate{key: b, root: path.Dir(b), members: []string{b}}
			candidates = append(candidates, c)
			claims[b] = []*candidate{c}
		}
	}
	for p, owners := range claims {
		if len(owners) > 1 {
			unassigned = append(unassigned, Unassigned{Path: p, Reason: "competing_roots"})
			for _, c := range owners {
				c.reasons = append(c.reasons, "competing_roots")
			}
		}
	}
	shared := map[string][]string{}
	for p := range byPath {
		if gradleSettings(p) || gradleBuild(p) {
			continue
		}
		dir := path.Dir(p)
		base := path.Base(p)
		// Project files stay local even in a directory named gradle. A
		// gradle.lockfile can also match the legacy configuration layout.
		if base == "gradle.properties" || gradleLockfile(p) && !isLegacyGradleLock(p) || base == "gradle.lockfile" {
			shared[dir] = append(shared[dir], p)
		}
		switch {
		case strings.HasSuffix(base, ".versions.toml") && path.Base(dir) == "gradle":
			root := path.Dir(dir)
			shared[root] = append(shared[root], p)
		case base == "gradle-wrapper.properties" || isLegacyGradleLock(p):
			root := path.Dir(path.Dir(dir))
			shared[root] = append(shared[root], p)
		}
	}
	buildSrcInputs := map[string][]string{}
	for p := range byPath {
		for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
			if path.Base(dir) != "buildSrc" {
				continue
			}
			rel := strings.TrimPrefix(p, dir+"/")
			if !strings.HasPrefix(rel, "src/") && !strings.Contains(rel, "/src/") && (gradleSettings(p) || gradleBuild(p) || path.Base(p) == "gradle.properties" || strings.HasSuffix(p, ".versions.toml")) {
				owner := path.Dir(dir)
				buildSrcInputs[owner] = append(buildSrcInputs[owner], p)
			}
			break
		}
	}
	catalogCache := map[string][]string{}
	catalogPaths := func(name string, f AdapterFile) []string {
		if paths, ok := catalogCache[name]; ok {
			return paths
		}
		paths := GradleCatalogPaths(name, f.Data)
		catalogCache[name] = paths
		return paths
	}
	// Nested buildSrc settings may wire catalogs outside the default layout.
	// Include their selected targets in the enclosing build's inputs too.
	for settingsPath, f := range byPath {
		if !gradleSettings(settingsPath) || f.Status != "complete" {
			continue
		}
		for dir := path.Dir(settingsPath); dir != "."; dir = path.Dir(dir) {
			if path.Base(dir) != "buildSrc" {
				continue
			}
			owner := path.Dir(dir)
			for _, target := range catalogPaths(settingsPath, f) {
				if _, ok := byPath[target]; ok {
					buildSrcInputs[owner] = append(buildSrcInputs[owner], target)
				}
			}
			break
		}
	}
composites:
	for _, owner := range slices.Sorted(maps.Keys(buildSrcComposites)) {
		for _, dir := range unique(buildSrcComposites[owner]) {
			for _, name := range compositeFiles {
				target := path.Join(dir, name)
				if f, ok := byPath[target]; ok {
					buildSrcInputs[owner] = append(buildSrcInputs[owner], target)
					if gradleSettings(target) && f.Status == "complete" {
						for _, catalog := range catalogPaths(target, f) {
							work++
							if work > maxWork {
								truncated = true
								break composites
							}
							if _, ok := byPath[catalog]; ok {
								buildSrcInputs[owner] = append(buildSrcInputs[owner], catalog)
							}
						}
					}
				}
			}
		}
	}
	for owner := range buildSrcInputs {
		buildSrcInputs[owner] = unique(buildSrcInputs[owner])
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].key < candidates[j].key })
	units := []mapdoc.ResolutionUnit{}
	outputBudget := gradleOutputBytes - (1 << 20)
	omittedAt := len(candidates)
	for candidateIndex, c := range candidates {
		u := Unit{AdapterVersion: "gradle-local-inputs-v2", ID: "gradle:" + c.key, Ecosystem: "gradle", Root: c.root, Members: []string{}, Inputs: []Input{}, ExternalReferences: []ExternalReference{}, Relationships: []Relationship{}, ReasonCodes: []string{}, Coverage: Coverage{LocalMembership: "complete", LocalInputs: "complete", ExternalInputs: "unknown"}}
		if buildSrcRoots[c.root] {
			c.reasons = append(c.reasons, "gradle_buildsrc_uninspected")
			u.Conditions = append(u.Conditions, condition(c.key, "gradle_buildsrc_uninspected"))
		}
		if gradleSettings(c.key) {
			logic, syntax := false, false
			for _, reason := range c.reasons {
				switch reason {
				case "settings_build_logic_unresolved", "gradle_member_unresolved":
					logic = true
				case "settings_unsupported":
					syntax = true
				}
			}
			if logic {
				u.Conditions = append(u.Conditions, condition(c.key, "gradle_build_logic_unresolved"))
			}
			if syntax {
				u.Conditions = append(u.Conditions, condition(c.key, "gradle_build_syntax_unsupported"))
			}
		}
		roles := map[string]string{}
		for _, m := range c.members {
			if len(claims[m]) == 1 {
				u.Members = append(u.Members, m)
				roles[m] = gradleRole(m)
			}
		}
		for _, edge := range c.relationships {
			if len(claims[edge.From]) == 1 && len(claims[edge.To]) == 1 {
				u.Relationships = append(u.Relationships, edge)
			}
		}
		// Build logic is not evaluated, even when its declared files are hashed.
		for _, p := range buildSrcInputs[c.root] {
			work++
			if work > maxWork {
				truncated = true
				break
			}
			role := gradleRole(p)
			if strings.HasSuffix(p, ".toml") {
				role = "version-catalog"
			}
			roles[p] = role
			u.Relationships = append(u.Relationships, Relationship{From: c.key, To: p, Kind: "gradle-buildsrc", Evidence: c.key})
		}

		for _, target := range unique(c.catalogs) {
			work++
			if work > maxWork {
				truncated = true
				break
			}
			if _, ok := byPath[target]; ok {
				roles[target] = "version-catalog"
				u.Relationships = append(u.Relationships, Relationship{From: c.key, To: target, Kind: "gradle-catalog", Evidence: c.key})
			} else {
				c.reasons = append(c.reasons, "gradle_catalog_uninspected")
			}
		}
		for _, dir := range unique(c.composites) {
			work++
			if work > maxWork {
				truncated = true
				break
			}
			found := false
			for _, name := range compositeFiles {
				target := path.Join(dir, name)
				if _, ok := byPath[target]; ok {
					found = true
					roles[target] = gradleRole(target)
					u.Relationships = append(u.Relationships, Relationship{From: c.key, To: target, Kind: "gradle-composite", Evidence: c.key})
				}
			}
			if !found {
				c.reasons = append(c.reasons, "gradle_composite_uninspected")
			}
		}
		// Root-scoped shared inputs feed this build; nested independent settings cut
		// off descendants. Member-specific lockfiles/properties are handled below.
		for _, p := range shared[c.root] {
			roles[p] = gradleRole(p)
		}
		var projectDirs []string
		for _, m := range u.Members {
			if gradleBuild(m) {
				projectDirs = append(projectDirs, path.Dir(m))
			}
		}
		for _, dir := range unique(c.scriptless) {
			if scriptlessOwners[dir] == 1 {
				projectDirs = append(projectDirs, dir)
			}
		}
		for _, dir := range projectDirs {
			for _, p := range shared[dir] {
				if path.Base(path.Dir(p)) == "dependency-locks" {
					roles[p] = gradleRole(p)
				}
			}
			for _, name := range []string{"gradle.properties", "gradle.lockfile", "buildscript-gradle.lockfile"} {
				p := path.Join(dir, name)
				if _, ok := byPath[p]; ok {
					roles[p] = gradleRole(p)
				}
			}
		}
		aliases := map[string]bool{}
		catalog := path.Join(c.root, "gradle/libs.versions.toml")
		if f, ok := byPath[catalog]; ok && f.Status == "complete" {
			obj, err := declarations.ValidateTOML(f.Data)
			libraries, validLibraries := obj["libraries"].(map[string]any)
			versions, validVersions := obj["versions"].(map[string]any)
			if err != nil || obj["libraries"] != nil && !validLibraries || obj["versions"] != nil && !validVersions {
				c.reasons = append(c.reasons, "invalid_gradle_catalog")
			} else {
				for k, entry := range libraries {
					alias := gradleAliasSeparators.Replace(k)
					_, duplicate := aliases[alias]
					aliases[alias] = !duplicate && validGradleCatalogLibrary(entry, versions)
					if !aliases[alias] {
						c.reasons = append(c.reasons, "invalid_gradle_catalog")
					}
				}
			}
		}
		for _, m := range u.Members {
			if gradleBuild(m) && byPath[m].Status == "complete" {
				deps, reasons := gradleDependencies(m, byPath[m].Data, aliases, &outputBudget)
				if outputBudget < 0 {
					truncated = true
				}
				u.GradleDependencies = append(u.GradleDependencies, deps...)
				reasons = unique(reasons)
				for _, reason := range reasons {
					u.Conditions = append(u.Conditions, condition(m, reason))
				}
				c.reasons = append(c.reasons, reasons...)
			}
		}
		for p, role := range roles {
			f := byPath[p]
			in := Input{Path: p, Roles: []string{role}, Status: f.Status}
			if f.Status == "complete" {
				in.SHA256 = f.SHA256
			} else {
				c.reasons = append(c.reasons, "input_"+f.Status)
			}
			u.Inputs = append(u.Inputs, in)
		}
		if truncated {
			c.reasons = append(c.reasons, "resolution_limit")
		}
		u.ReasonCodes = unique(append(u.ReasonCodes, c.reasons...))
		if len(u.ReasonCodes) > 0 {
			u.Coverage.LocalMembership = "partial"
			u.Coverage.LocalInputs = "partial"
		}
		sort.Strings(u.Members)
		sort.Slice(u.Inputs, func(i, j int) bool { return u.Inputs[i].Path < u.Inputs[j].Path })
		u.Lockfile = gradleLock(&u, byPath, c.includesBuild || len(c.composites) > 0)
		sort.Slice(u.Relationships, func(i, j int) bool { return u.Relationships[i].To < u.Relationships[j].To })
		sort.Slice(u.GradleDependencies, func(i, j int) bool {
			a, b := u.GradleDependencies[i], u.GradleDependencies[j]
			return cmp.Or(strings.Compare(a.Evidence, b.Evidence), strings.Compare(a.Configuration, b.Configuration), strings.Compare(a.Value, b.Value)) < 0
		})
		u.Fingerprint = Fingerprint{Algorithm: "sha256", RuleSet: FingerprintRuleSet, Status: "partial"}
		if u.Coverage.LocalMembership == "complete" && u.Coverage.LocalInputs == "complete" && len(u.Members) > 0 {
			u.Fingerprint.Status = "complete"
			u.Fingerprint.Digest = mapdoc.ResolutionDigest(u.Inputs)
		}
		cost := len(u.ID) + len(u.Root) + 256
		for _, m := range u.Members {
			cost += len(m) + 8
		}
		for _, in := range u.Inputs {
			cost += len(in.Path) + 160
		}
		for _, e := range u.Relationships {
			cost += len(e.From) + len(e.To) + len(e.Evidence) + 96
		}
		for _, c := range u.Conditions {
			cost += len(c.Path) + len(c.Code) + 96
		}
		if l := u.Lockfile; l != nil {
			for _, p := range slices.Concat(l.ExpectedPaths, l.Paths) {
				cost += len(p) + 8
			}
		}
		if cost > outputBudget {
			truncated = true
			omittedAt = candidateIndex
			break
		}
		outputBudget -= cost
		units = append(units, u)
	}
	for _, c := range candidates[omittedAt:] {
		for _, m := range c.members {
			unassigned = append(unassigned, Unassigned{Path: m, Reason: "resolution_limit"})
		}
	}
	// A standalone catalog or lockfile has no Gradle root to carry its
	// identity. Exclude every file already represented by a retained unit.
	unowned := map[string]bool{}
	for name := range byPath {
		if IsAdapterLock(name) || strings.HasSuffix(name, ".versions.toml") {
			unowned[name] = true
		}
	}
	if len(unowned) > 0 {
		for _, u := range units {
			for _, in := range u.Inputs {
				delete(unowned, in.Path)
			}
		}
		questionGradleGaps(units, unowned)
		for name := range unowned {
			unassigned = append(unassigned, unownedInput(name, byPath[name]))
		}
	}
	sort.Slice(unassigned, func(i, j int) bool {
		if unassigned[i].Path != unassigned[j].Path {
			return unassigned[i].Path < unassigned[j].Path
		}
		return unassigned[i].Reason < unassigned[j].Reason
	})
	// One manifest has one assignment or one qualification, even when several
	// omitted candidates made competing claims on it.
	uniqueUnassigned := unassigned[:0]
	for _, item := range unassigned {
		if len(uniqueUnassigned) == 0 || uniqueUnassigned[len(uniqueUnassigned)-1].Path != item.Path {
			uniqueUnassigned = append(uniqueUnassigned, item)
		}
	}
	unassigned = uniqueUnassigned
	// Reserve space for bounded evidence about units omitted by the output cap.
	if outputBudget < 0 {
		outputBudget = 0
	}
	outputBudget += 1 << 20
	for i, item := range unassigned {
		cost := len(item.Path) + len(item.Reason) + 32
		if item.SHA256 != "" {
			cost += len(item.SHA256) + 12
		}
		if cost > outputBudget {
			unassigned = unassigned[:i]
			truncated = true
			break
		}
		outputBudget -= cost
	}
	if truncated {
		for i := range units {
			u := &units[i]
			u.ReasonCodes = unique(append(u.ReasonCodes, "resolution_limit"))
			u.Coverage.LocalMembership, u.Coverage.LocalInputs = "partial", "partial"
			u.Fingerprint.Status, u.Fingerprint.Digest = "partial", ""
		}
	}
	return units, unassigned, truncated
}

// Only confirm library aliases whose declarations have a supported shape.
// TOML decoding alone accepts values that Gradle cannot use as libraries.
func validGradleCatalogLibrary(value any, versions map[string]any) bool {
	if s, ok := value.(string); ok {
		return strings.Count(s, ":") == 2 && gradleCoordinate.MatchString(s)
	}
	m, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for k := range m {
		if k != "module" && k != "group" && k != "name" && k != "version" {
			return false
		}
	}
	module, hasModule := m["module"]
	group, hasGroup := m["group"]
	name, hasName := m["name"]
	if hasModule {
		s, ok := module.(string)
		if !ok || hasGroup || hasName || strings.Count(s, ":") != 1 || !gradleCoordinate.MatchString(s) {
			return false
		}
	} else {
		g, gok := group.(string)
		n, nok := name.(string)
		if !hasGroup || !hasName || !gok || !nok || strings.Contains(g, ":") || strings.Contains(n, ":") || !gradleCoordinate.MatchString(g+":"+n) {
			return false
		}
	}
	if version, exists := m["version"]; exists {
		switch v := version.(type) {
		case string:
			return v != "" && strings.TrimSpace(v) == v
		case map[string]any:
			if _, hasRef := v["ref"]; hasRef {
				if len(v) != 1 {
					return false
				}
				ref, ok := v["ref"].(string)
				version, found := versions[ref]
				return ok && ref != "" && found && validGradleVersion(version)
			}
			return validGradleVersion(v)
		default:
			return false
		}
	}
	return true
}

// validGradleVersion accepts Gradle's literal rich-version constraints.
func validGradleVersion(v any) bool {
	switch value := v.(type) {
	case string:
		return value != "" && strings.TrimSpace(value) == value
	case map[string]any:
		if len(value) == 0 {
			return false
		}
		for key, item := range value {
			switch key {
			case "strictly", "require", "prefer":
				text, ok := item.(string)
				if !ok || text == "" || strings.TrimSpace(text) != text {
					return false
				}
			case "reject":
				rejected, ok := item.([]any)
				if !ok || len(rejected) == 0 {
					return false
				}
				for _, x := range rejected {
					text, ok := x.(string)
					if !ok || text == "" || strings.TrimSpace(text) != text {
						return false
					}
				}
			default:
				return false
			}
		}
		return true
	default:
		return false
	}
}

// Return the validated alternating literals and commas, without parentheses.
// A trailing comma is allowed in a parenthesized call.
func gradleIncludeArgs(tokens []gradlelexer.ScriptToken, i int) []gradlelexer.ScriptToken {
	j := i + 1
	wrapped := j < len(tokens) && !tokens[j].Literal && tokens[j].Value == "("
	if wrapped {
		j++
	}
	start := j
	expectValue := true
	for j < len(tokens) {
		t := tokens[j]
		if wrapped && !t.Literal && t.Value == ")" {
			if j == start {
				return nil
			}
			if j+1 < len(tokens) {
				next := tokens[j+1]
				if next.Line == t.Line && (next.Literal || (next.Value != ";" && next.Value != "}")) {
					return nil
				}
				if !next.Literal && strings.Contains("+-*/%?.[<>=!&|", next.Value) && len(next.Value) == 1 {
					return nil
				}
			}
			return tokens[start:j]
		}
		if !wrapped && (t.Line != tokens[i].Line || (!t.Literal && (t.Value == ";" || t.Value == "}"))) {
			break
		}
		if expectValue {
			if !t.Literal || t.Value == "" {
				return nil
			}
			expectValue = false
		} else {
			if t.Literal || t.Value != "," {
				return nil
			}
			expectValue = true
		}
		j++
	}
	if wrapped || expectValue {
		return nil
	}
	return tokens[start:j]
}

// An unbraced condition can precede a dependencies block on another
// line. Match the controlling parentheses, including nested calls.
func standaloneGradleBlock(tokens []gradlelexer.ScriptToken, name int) bool {
	if name == 0 {
		return true
	}
	prev := tokens[name-1]
	if prev.Line == tokens[name].Line {
		return !prev.Literal && (prev.Value == ";" || prev.Value == "}")
	}
	if prev.Literal {
		return true
	}
	if prev.Value != ")" {
		return !slices.Contains([]string{"else", ".", "do"}, prev.Value)
	}
	depth := 1
	for i := name - 2; i >= 0; i-- {
		if tokens[i].Literal {
			continue
		}
		switch tokens[i].Value {
		case ")":
			depth++
		case "(":
			depth--
			if depth == 0 {
				return i == 0 || tokens[i-1].Literal || !slices.Contains([]string{"if", "when", "for", "while"}, tokens[i-1].Value)
			}
		}
	}
	return false
}

// Only standalone literal applications of Gradle's built-in JVM plugins
// are transparent to this reader. A version, alias, expression, or additional
// statement in the block leaves the entire application unevaluated.
func coreGradlePlugins(tokens []gradlelexer.ScriptToken, start int, kotlin bool) bool {
	if !standaloneGradleBlock(tokens, start) {
		return false
	}
	i := start + 1
	take := func(symbol string) bool {
		if i >= len(tokens) || tokens[i].Literal || tokens[i].Value != symbol {
			return false
		}
		i++
		return true
	}
	core := func(literal bool) bool {
		if i >= len(tokens) || tokens[i].Literal != literal {
			return false
		}
		switch tokens[i].Value {
		case "java", "java-library", "application", "war", "groovy", "scala":
			i++
			return true
		}
		return false
	}
	if tokens[start].Value == "apply" {
		wrapped := take("(")
		assign := ":"
		if kotlin {
			if !wrapped {
				return false
			}
			assign = "="
		}
		if !take("plugin") || !take(assign) || !core(true) || wrapped && !take(")") {
			return false
		}
	} else {
		if !take("{") {
			return false
		}
		for !take("}") {
			if take("id") {
				wrapped := take("(")
				if kotlin && !wrapped || !core(true) || wrapped && !take(")") {
					return false
				}
			} else if kotlin && take("`") {
				if !core(false) || !take("`") {
					return false
				}
			} else if !kotlin || !core(false) || tokens[i-1].Value == "java-library" {
				return false
			}
			if !take(";") && i < len(tokens) && tokens[i].Line == tokens[i-1].Line && tokens[i].Value != "}" {
				return false
			}
		}
	}
	if i == len(tokens) || take(";") {
		return true
	}
	next := tokens[i]
	return next.Line > tokens[i-1].Line && !next.Literal && gradleConfigName.MatchString(next.Value)
}

// gradleDependencies recognizes only literal calls in a dependencies block.
// Any expression outside that small subset is preserved as unresolved evidence.
func gradleDependencies(filename string, data []byte, aliases map[string]bool, budget *int) ([]mapdoc.GradleDependency, []string) {
	kotlin := strings.HasSuffix(filename, ".kts")
	tokens, ok := gradlelexer.Script(data, kotlin)
	if !ok {
		return nil, []string{"gradle_build_syntax_unsupported"}
	}
	var stack []string
	conditionalStatement := false
	var out []mapdoc.GradleDependency
	var reasons []string
	emit := func(d mapdoc.GradleDependency) bool {
		cost := len(d.Evidence) + len(d.Configuration) + len(d.Value) + len(d.Kind) + 96
		if cost > *budget {
			*budget = -1
			reasons = append(reasons, "resolution_limit")
			return false
		}
		*budget -= cost
		out = append(out, d)
		return true
	}
	// Rules in the script itself can override a literal declaration.
	if gradleChangesResolution(tokens) {
		reasons = append(reasons, "gradle_build_logic_unresolved")
	}
	// A closure that configures one declaration is covered by that
	// declaration's own observation.
	const ownedBlock = "<declaration>"
	ownClosure := -1
	depth := 0
	for i, t := range tokens {
		if t.Literal {
			continue
		}
		switch t.Value {
		case "{", "(", "[":
			depth++
		case "}", ")", "]":
			depth--
		case "plugins", "apply":
			if depth == 0 && coreGradlePlugins(tokens, i, kotlin) {
				continue
			}
			fallthrough
		case "buildscript", "subprojects", "allprojects":
			reasons = append(reasons, "gradle_build_logic_unresolved")
		case "dependencies":
			// Calls such as dependencies.add(...) bypass the block grammar.
			if i+1 < len(tokens) && !tokens[i+1].Literal && tokens[i+1].Value == "." {
				reasons = append(reasons, "gradle_build_logic_unresolved")
			}
		}
	}
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		if !t.Literal && t.Value == "{" {
			conditionalStatement = false
			name := ""
			if i > 0 && !tokens[i-1].Literal {
				name = tokens[i-1].Value
			}
			if name == "dependencies" && (len(stack) != 0 || !standaloneGradleBlock(tokens, i-1)) {
				reasons = append(reasons, "gradle_build_logic_unresolved")
				name = ""
			}
			if len(stack) > 0 && stack[0] == "dependencies" {
				if i == ownClosure || slices.Contains(stack, ownedBlock) {
					name = ownedBlock
				} else if len(stack) > 1 || name != "constraints" {
					// Declarations inside another closure are never read.
					reasons = append(reasons, "gradle_declaration_unread")
				}
			}
			stack = append(stack, name)
			continue
		}
		if !t.Literal && t.Value == "}" {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			} else {
				reasons = append(reasons, "gradle_build_syntax_unsupported")
			}
			continue
		}
		inDependencies := (len(stack) == 1 && stack[0] == "dependencies") || (len(stack) == 2 && stack[0] == "dependencies" && stack[1] == "constraints")
		if !inDependencies {
			continue
		}
		statementStart := i == 0 || tokens[i-1].Line != t.Line || slices.Contains([]string{"{", "}", ";", ")"}, tokens[i-1].Value)
		if t.Literal {
			// Kotlin supports invoking a literal configuration name directly.
			// Other string expressions at statement start remain uninspected.
			if !statementStart {
				continue
			}
			if !kotlin || !gradleConfigName.MatchString(t.Value) || i+1 >= len(tokens) || tokens[i+1].Literal || tokens[i+1].Value != "(" {
				reasons = append(reasons, "gradle_dependency_unresolved", "gradle_declaration_unread")
				continue
			}
		} else if statementStart && (t.Value == "<dynamic>" || t.Value == "(") {
			reasons = append(reasons, "gradle_dependency_unresolved", "gradle_declaration_unread")
			continue
		}
		if !t.Literal && (t.Value == "if" || t.Value == "else" || t.Value == "when" || t.Value == "for" || t.Value == "while") {
			conditionalStatement = true
			reasons = append(reasons, "gradle_build_logic_unresolved")
			continue
		}
		if !gradleConfigName.MatchString(t.Value) || (!t.Literal && t.Value == "constraints") {
			continue
		}
		// Only the first token on a source line is a declaration, except for an
		// immediately opened dependencies/constraints block on the same line.
		if !statementStart {
			continue
		}
		// Arguments can hold more names, but their end is only found once.
		several := false
		if i >= ownClosure {
			ownClosure = gradleArgumentsEnd(tokens, i+1)
			several = gradleSeveralPackages(tokens, i+1, ownClosure)
		}
		d := mapdoc.GradleDependency{Configuration: t.Value, Kind: "dependency", Value: "<unresolved>", Evidence: filename, State: "unresolved"}
		if stack[len(stack)-1] == "constraints" {
			d.Kind = "constraint"
		}
		j := i + 1
		wrapped := false
		if j < len(tokens) && tokens[j].Value == "(" && !tokens[j].Literal {
			wrapped = true
			j++
		}
		platform := false
		if j < len(tokens) && !tokens[j].Literal && (tokens[j].Value == "platform" || tokens[j].Value == "enforcedPlatform") {
			platform = true
			j++
			if j >= len(tokens) || tokens[j].Value != "(" {
				if !emit(d) {
					break
				}
				reasons = append(reasons, "gradle_dependency_unresolved")
				continue
			}
			j++
		}
		value := ""
		alias := false
		if j < len(tokens) && tokens[j].Literal && gradleCoordinate.MatchString(tokens[j].Value) {
			value = tokens[j].Value
			if versiontext.Withhold(versiontext.JVMVersion(value)) {
				value = ""
			}
			j++
		} else if j < len(tokens) && !tokens[j].Literal && tokens[j].Value == "libs" {
			j++
			var parts []string
			for j+1 < len(tokens) && tokens[j].Value == "." && !tokens[j].Literal && gradleConfigName.MatchString(tokens[j+1].Value) && !tokens[j+1].Literal {
				parts = append(parts, tokens[j+1].Value)
				j += 2
			}
			if len(parts) > 0 {
				value = "libs." + strings.Join(parts, ".")
				alias = true
			}
		}
		if platform {
			if j >= len(tokens) || tokens[j].Value != ")" {
				value = ""
			} else {
				j++
			}
			if d.Kind == "constraint" {
				d.Kind = "constraint_platform"
			} else {
				d.Kind = "platform"
			}
		}
		if wrapped {
			if j >= len(tokens) || tokens[j].Value != ")" {
				value = ""
			} else {
				j++
			}
		}
		if j < len(tokens) && tokens[j].Line == tokens[j-1].Line && (tokens[j].Literal || (tokens[j].Value != "}" && tokens[j].Value != ";")) {
			value = ""
		}
		if conditionalStatement {
			value = ""
			conditionalStatement = false
		}
		if value != "" {
			// A multiline call can put an accessor at the start of a line.
			// Resume after its arguments, so it cannot become a second call.
			i = j - 1
			d.Value = value
			d.State = "declared"
			if alias && !aliases[strings.TrimPrefix(value, "libs.")] {
				d.State = "unresolved"
				reasons = append(reasons, "gradle_catalog_alias_unresolved")
			}
			several = strings.HasPrefix(value, "libs.bundles.")
		} else {
			reasons = append(reasons, "gradle_dependency_unresolved")
		}
		if several {
			// One observation cannot stand for every package in the call.
			reasons = append(reasons, "gradle_declaration_unread")
		}
		if !emit(d) {
			break
		}
	}
	if len(stack) != 0 {
		reasons = append(reasons, "gradle_build_syntax_unsupported")
	}
	return out, reasons
}

// gradleArgumentsEnd returns the index after a call's parenthesized arguments,
// or after bare arguments on the same line.
func gradleArgumentsEnd(tokens []gradlelexer.ScriptToken, i int) int {
	depth := 0
	for start := i; i < len(tokens); i++ {
		if tokens[i].Literal {
			continue
		}
		if depth == 0 && (tokens[i].Value == "{" || tokens[i].Value == "}" || i > start && tokens[i].Line != tokens[i-1].Line) {
			break
		}
		switch tokens[i].Value {
		case "(", "[":
			depth++
		case ")", "]":
			if depth--; depth == 0 && tokens[start].Value == "(" {
				return i + 1
			}
		}
	}
	return i
}

// gradleSeveralPackages reports whether one call's arguments, up to end, can
// name more than one package. A variable can hold a list.
func gradleSeveralPackages(tokens []gradlelexer.ScriptToken, i, end int) bool {
	is := func(j int, value string) bool { return j < end && !tokens[j].Literal && tokens[j].Value == value }
	if is(i, "(") {
		i, end = i+1, end-1
	}
	if is(i, "[") {
		return !is(i+2, ":")
	}
	packages, depth, start := 0, 0, i
	for j := i; j <= end; j++ {
		if j < end && (depth > 0 || !is(j, ",")) {
			switch {
			case is(j, "("), is(j, "["), is(j, "{"):
				depth++
			case is(j, ")"), is(j, "]"), is(j, "}"):
				depth--
			}
			continue
		}
		argument := tokens[start:min(j, end)]
		start = j + 1
		if len(argument) == 0 || argument[0].Value == "{" || len(argument) > 1 && (argument[1].Value == ":" || argument[1].Value == "=") {
			continue // A closure or a named part of one coordinate.
		}
		if argument[0].Literal {
			if strings.Contains(argument[0].Value, ":") {
				packages++
			}
			continue
		}
		packages++
		accessor := !slices.ContainsFunc(argument, func(t gradlelexer.ScriptToken) bool {
			return t.Literal || t.Value != "." && !gradleConfigName.MatchString(t.Value)
		})
		if accessor && argument[0].Value != "projects" && (argument[0].Value != "libs" || len(argument) > 2 && argument[2].Value == "bundles") {
			return true
		}
	}
	return packages > 1
}

func safeGradleRelative(s string) bool {
	return s != "" && !strings.HasPrefix(s, "/") && !strings.ContainsAny(s, "\\:$*?[]{}\x00\r\n")
}

// GradleCatalogPaths identifies deferred TOML reads using the same literal
// grammar as the relationship builder. Unrelated TOML never consumes a slot.
func GradleCatalogPaths(name string, data []byte) []string {
	if !gradleSettings(name) {
		return nil
	}
	tokens, ok := gradlelexer.Script(data, strings.HasSuffix(name, ".kts"))
	if !ok {
		return nil
	}
	return literalCatalogs(path.Dir(name), tokens)
}

func literalCatalogs(root string, tokens []gradlelexer.ScriptToken) []string {
	var out []string
	depth, catalog, management := 0, -1, -1
	for i, t := range tokens {
		if t.Literal {
			continue
		}
		switch t.Value {
		case "{", "(", "[":
			depth++
		case "}", ")", "]":
			depth--
			if depth < catalog {
				catalog = -1
			}
			if depth < management {
				management = -1
			}
		case "dependencyResolutionManagement":
			if depth == 0 && i+1 < len(tokens) && tokens[i+1].Value == "{" {
				management = depth + 1
			}
		case "versionCatalogs":
			if depth == management && i+1 < len(tokens) && tokens[i+1].Value == "{" {
				catalog = depth + 1
			}
		case "from":
			if catalog < 0 || depth < catalog {
				continue
			}
			j := i + 1
			wrapped := j < len(tokens) && !tokens[j].Literal && tokens[j].Value == "("
			if wrapped {
				j++
			}
			if j+3 >= len(tokens) || tokens[j].Literal || tokens[j].Value != "files" || tokens[j+1].Literal || tokens[j+1].Value != "(" || !tokens[j+2].Literal || tokens[j+3].Literal || tokens[j+3].Value != ")" || !safeGradleRelative(tokens[j+2].Value) {
				continue
			}
			end := j + 4
			if wrapped {
				if end >= len(tokens) || tokens[end].Literal || tokens[end].Value != ")" {
					continue
				}
				end++
			}
			if end < len(tokens) && tokens[end].Line == tokens[end-1].Line && (tokens[end].Literal || tokens[end].Value != "}" && tokens[end].Value != ";") {
				continue
			}
			target := path.Join(root, tokens[j+2].Value)
			if ValidPath(target) && strings.HasSuffix(target, ".toml") {
				out = append(out, target)
			}
		}
	}
	return unique(out)
}
