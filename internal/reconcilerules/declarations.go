package reconcilerules

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/manifestfacts"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

var atomPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
var pinned = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)
var pyName = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)(.*)$`)

func atom(s string) bool {
	return len(s) <= 4096 && atomPattern.MatchString(s) && !manifestfacts.WithholdVersion(s)
}
func exact(s string) bool {
	return atom(s) && !strings.EqualFold(s, "LATEST") && !strings.EqualFold(s, "RELEASE") && !strings.EqualFold(s, "latest.integration") && !strings.EqualFold(s, "latest.release")
}
func safe(s string) bool {
	return len(s) <= 4096 && utf8.ValidString(s) && !strings.ContainsAny(s, "$`{}\\\"'\n\r\t") && !strings.Contains(s, "://") && strings.IndexFunc(s, unicode.IsControl) < 0 && !manifestfacts.WithholdVersion(s)
}

func parse(member string, r declarations.Requirement) (Direct, bool) {
	d := Direct{Member: member, VersionSource: member}
	if safe(r.Evidence) && r.Evidence != "" && r.Evidence != "." && path.Clean(r.Evidence) == r.Evidence && !strings.HasPrefix(r.Evidence, "/") && !strings.HasPrefix(r.Evidence, "../") {
		d.VersionSource = r.Evidence
	}
	value := strings.TrimSpace(r.Value)
	switch r.Kind {
	case "maven-dependency":
		d.Ecosystem, d.Scope = "maven", "compile"
		parts := strings.Split(value, ":")
		if len(parts) >= 2 && len(parts) <= 3 && atom(parts[0]) && atom(parts[1]) {
			d.Key = parts[0] + ":" + parts[1]
			d.Coordinate = d.Key
			if len(parts) == 3 {
				d.Version = parts[2]
			}
		}
		if r.Maven != nil {
			q := r.Maven
			if q.Scope != nil {
				d.Scope = *q.Scope
			}
			if q.Optional != nil && *q.Optional != "false" {
				d.Reason = "optional_or_unresolved_dependency"
			}
			if q.Type != nil && *q.Type != "jar" {
				d.Reason = first(d.Reason, "unsupported_dependency_type")
			}
			if q.Classifier != nil {
				d.Reason = first(d.Reason, "unsupported_dependency_classifier")
			}
		}
		if !mavenScope(d.Scope) {
			d.Reason = first(d.Reason, "unresolved_dependency_scope")
		}
	case "package-reference":
		if !strings.HasSuffix(strings.ToLower(path.Base(member)), "proj") && !strings.HasSuffix(strings.ToLower(path.Base(member)), ".config") {
			return d, false
		}
		d.Ecosystem, d.Scope = "nuget", "all"
		d.Coordinate, d.Version, _ = strings.Cut(value, "@")
		if atom(d.Coordinate) {
			d.Key = strings.ToLower(d.Coordinate)
		}
		if d.Version != "" && !resolutionrules.PlainNuGetVersion(d.Version) {
			d.Reason = "unresolved_declaration_version"
		}
	case "npm-dependency":
		d.Ecosystem, d.Scope = "npm", r.Condition
		name := value
		if at := strings.LastIndex(value, "@"); at > 0 {
			name, d.Version = value[:at], value[at+1:]
		}
		if strings.HasPrefix(name, "@") {
			scope, n, ok := strings.Cut(name[1:], "/")
			if ok && atom(scope) && atom(n) {
				d.Key = name
			}
		} else if atom(name) {
			d.Key = name
		}
		d.Coordinate = d.Key
		if !pinned.MatchString(d.Version) || !semver.IsValid("v"+d.Version) {
			d.Reason = "unresolved_declaration_version"
		}
		if d.Scope == "optionalDependencies" || d.Scope == "peerDependencies" {
			d.Reason = first(d.Reason, "optional_or_peer_dependency")
		}
		if !slices.Contains([]string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies"}, d.Scope) {
			d.Reason = first(d.Reason, "unresolved_dependency_scope")
		}
	case "go-require":
		if r.Condition == "indirect declaration" {
			return d, false
		}
		d.Ecosystem, d.Scope = "golang", "all"
		d.Coordinate, d.Version, _ = strings.Cut(value, "@")
		if module.CheckPath(d.Coordinate) == nil {
			d.Key = d.Coordinate
		}
		if !semver.IsValid(d.Version) || d.Key != "" && module.Check(d.Key, d.Version) != nil {
			d.Reason = "unresolved_declaration_version"
		}
	case "python-dependency":
		d.Ecosystem, d.Scope = "pypi", "runtime"
		m := pyName.FindStringSubmatch(value)
		if m != nil {
			d.Coordinate = m[1]
			d.Key = manifestfacts.PythonKey(m[1])
			rest := strings.TrimSpace(m[2])
			if strings.HasPrefix(rest, "[") {
				d.Reason = "unsupported_python_extras"
			}
			if strings.HasPrefix(rest, "==") && !strings.HasPrefix(rest, "===") {
				d.Version = strings.TrimSpace(rest[2:])
			}
		}
		if !exact(d.Version) {
			d.Reason = first(d.Reason, "unresolved_declaration_version")
		}
	case "cargo-dependency":
		d.Ecosystem = "cargo"
		d.Scope, _, _ = strings.Cut(r.Condition, ";")
		if !slices.Contains([]string{"dependencies", "dev-dependencies", "build-dependencies"}, d.Scope) {
			d.Reason = "unsupported_cargo_dependency_scope"
		}
		parts := strings.Fields(value)
		if len(parts) > 0 {
			d.Coordinate = parts[0]
			rest := strings.TrimSpace(strings.TrimPrefix(value, d.Coordinate))
			if strings.HasPrefix(rest, "(package=") {
				name, tail, ok := strings.Cut(rest[len("(package="):], ")")
				if ok {
					d.Coordinate = name
					rest = strings.TrimSpace(tail)
				}
			}
			if atom(d.Coordinate) {
				d.Key = strings.ReplaceAll(strings.ToLower(d.Coordinate), "_", "-")
			}
			if strings.HasPrefix(rest, "=") {
				d.Version = strings.TrimSpace(rest[1:])
			}
		}
		if !pinned.MatchString(d.Version) || !semver.IsValid("v"+d.Version) {
			d.Reason = first(d.Reason, "unresolved_declaration_version")
		}
		if strings.Contains(r.Condition, "target=") || strings.Contains(r.Condition, "optional=true") || !strings.HasSuffix(r.Condition, "; source=registry") {
			d.Reason = first(d.Reason, "conditional_or_nonregistry_cargo_dependency")
		}
	default:
		return d, false
	}
	if !safe(d.Key) || !safe(d.Coordinate) || !safe(d.Version) || !safe(d.Scope) {
		d.Key, d.Coordinate, d.Version, d.Scope = "", "", "", ""
		d.Reason = "unresolved_declaration_identity"
	}
	if d.Key == "" {
		d.Reason = first(d.Reason, "unresolved_declaration_identity")
	}
	if d.Version == "" || d.Ecosystem == "maven" && !exact(d.Version) {
		d.Reason = first(d.Reason, "unresolved_declaration_version")
	}
	conditional := r.State != "declared" || r.Condition != ""
	if r.Kind == "npm-dependency" && r.State == "declared" {
		conditional = false
	}
	if r.Kind == "cargo-dependency" && (r.State == "declared" || r.State == "conditional") &&
		slices.Contains([]string{"dependencies", "dev-dependencies", "build-dependencies"}, d.Scope) {
		conditional = false
	}
	if conditional {
		d.Reason = first(d.Reason, "conditional_or_unresolved_declaration")
	}
	return d, true
}

func gradleScope(s string) bool {
	return slices.Contains([]string{"implementation", "api", "runtimeOnly", "compileOnly", "testImplementation", "testRuntimeOnly", "testCompileOnly", "testApi", "compile", "runtime", "testCompile", "testRuntime"}, s)
}

// Qualify checks the caller's target and report population against source
// semantics. Identifying a target never evaluates conditional declarations.
func (d Direct) Qualify(scope, framework, runtime string) string {
	if d.Reason != "" && d.Reason != "unresolved_declaration_version" {
		return d.Reason
	}
	if len(d.Frameworks) > 0 {
		if framework == "" {
			return "target_framework_not_attested"
		}
		if !slices.Contains(d.Frameworks, framework) {
			return "target_framework_incompatible"
		}
	}
	if len(d.Runtimes) > 0 {
		if runtime == "" {
			return "runtime_identifier_not_attested"
		}
		if !slices.Contains(d.Runtimes, runtime) {
			return "runtime_identifier_incompatible"
		}
	}
	if scope == "all" {
		return d.Reason
	}
	if scope == "" || scope == "unknown" {
		return "dependency_scope_not_attested"
	}
	// An unknown scope cannot contradict a package that was observed.
	if d.Scope == scope || d.Scope == "" && d.AbsenceReason != "" {
		return d.Reason
	}
	switch d.RuleSet {
	case "maven-direct-package-comparison-v1":
		if scope == "runtime" && (d.Scope == "compile" || d.Scope == "runtime") {
			return d.Reason
		}
	case "gradle-direct-package-comparison-v1":
		if scope == "runtime" && slices.Contains([]string{"implementation", "api", "runtimeOnly", "compile", "runtime"}, d.Scope) {
			return d.Reason
		}
		if scope == "test" && strings.HasPrefix(d.Scope, "test") {
			return d.Reason
		}
	case "npm-direct-package-comparison-v1", "pnpm-direct-package-comparison-v1", "yarn-direct-package-comparison-v1", "bun-direct-package-comparison-v1":
		if scope == "runtime" && d.Scope == "dependencies" {
			return d.Reason
		}
		if (scope == "test" || scope == "development") && d.Scope == "devDependencies" {
			return d.Reason
		}
	case "nuget-direct-package-comparison-v1":
		// PackageReference alone does not identify runtime, test or build assets.
		// A runtime-only inventory cannot attest their absence.
		return "nuget_dependency_scope_unobserved"
	case "cargo-direct-package-comparison-v1":
		if scope == "runtime" && d.Scope == "dependencies" {
			return d.Reason
		}
		if scope == "test" && d.Scope == "dev-dependencies" {
			return d.Reason
		}
		if scope == "build" && d.Scope == "build-dependencies" {
			return d.Reason
		}
	}
	return "dependency_scope_incompatible_or_unmodeled"
}

// CompareVersion describes what can be concluded from a declaration and an
// observed resolved package version. A different minimum request does not
// predict the selected version. Python release tuples allow trailing zeros.
// Unknown or unmodeled comparisons must not be treated as conflicts.
func (d Direct) CompareVersion(observed string) string {
	if observed == "" || d.Version == "" {
		return "indeterminate"
	}
	if observed == d.Version {
		return "equal"
	}
	if d.RuleSet == ruleSet("gradle") {
		// Gradle selects the highest version requested across the graph.
		return "indeterminate"
	}
	switch d.Ecosystem {
	case "nuget", "golang":
		return "indeterminate"
	case "pypi":
		a, okA := pythonRelease(d.Version)
		b, okB := pythonRelease(observed)
		if okA && okB {
			if a == b {
				return "equal"
			}
			return "different"
		}
		return "indeterminate"
	default:
		return "different"
	}
}

// SameObservedVersion compares two report literals independently of the
// declaration, including when neither version satisfies that declaration.
func (d Direct) SameObservedVersion(a, b string) bool {
	d.Version = a
	return d.CompareVersion(b) == "equal"
}

// pythonRelease recognizes only numeric PEP 440 release tuples. Other forms
// are left indeterminate rather than approximating pre/post-release ordering.
func pythonRelease(v string) (string, bool) {
	parts := strings.Split(v, ".")
	for i, part := range parts {
		if part == "" {
			return "", false
		}
		for _, c := range part {
			if c < '0' || c > '9' {
				return "", false
			}
		}
		part = strings.TrimLeft(part, "0")
		if part == "" {
			part = "0"
		}
		parts[i] = part
	}
	for len(parts) > 1 && parts[len(parts)-1] == "0" {
		parts = parts[:len(parts)-1]
	}
	return strings.Join(parts, "."), true
}
