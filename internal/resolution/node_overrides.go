package resolution

import (
	"regexp"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/manifestfacts"
)

// Enough for large monorepos while keeping one condition per package small.
const maxNodeOverridePackages = 1024

// nodeOverrides lists the packages named by a manager's override fields. An
// override cannot change a package that it never names, so other direct
// declarations stay comparable. A selector outside the supported forms sets
// unscoped, and the caller must then qualify every declaration.
func nodeOverrides(settings map[string]any) (names []string, present, unscoped bool) {
	var walk func(any, int)
	walk = func(value any, depth int) {
		fields, ok := value.(map[string]any)
		if !ok {
			unscoped = unscoped || depth == 0
			return
		}
		if depth > 16 {
			unscoped = true
			return
		}
		for key, child := range fields {
			if key != "." || depth == 0 {
				targets, ok := overrideTargets(key)
				if !ok || len(names)+len(targets) > 4*maxNodeOverridePackages {
					unscoped = true
					return
				}
				names = append(names, targets...)
			}
			if _, nested := child.(map[string]any); nested {
				walk(child, depth+1)
			} else if _, text := child.(string); !text {
				unscoped = true
			}
		}
	}
	for _, field := range []string{"overrides", "resolutions", "patchedDependencies"} {
		if value, ok := settings[field]; ok {
			present = true
			walk(value, 0)
		}
	}
	names = unique(names)
	if len(names) > maxNodeOverridePackages {
		unscoped = true
	}
	return names, present, unscoped
}

// overrideTargets reads npm, pnpm and Yarn selectors. Parents in a nested
// selector are kept too, which can only widen the affected set.
func overrideTargets(selector string) ([]string, bool) {
	if selector == "" || len(selector) > 1024 {
		return nil, false
	}
	var out []string
	for _, part := range overrideParents(selector) {
		if part == "" {
			return nil, false
		}
		// Yarn separates parents with "/", and scoped names contain one.
		for part != "" {
			scope := ""
			if strings.HasPrefix(part, "@") {
				var ok bool
				scope, part, ok = strings.Cut(part, "/")
				if !ok {
					return nil, false
				}
				scope += "/"
			}
			component, rest, more := strings.Cut(part, "/")
			if more && rest == "" {
				return nil, false
			}
			part = rest
			if scope == "" && component == "**" && more {
				continue
			}
			base, version, versioned := strings.Cut(component, "@")
			// A descriptor can contain slashes of its own. Only discard a
			// recognized suffix at the end of a Yarn path.
			if versioned && (more || !overrideVersion(version)) {
				return nil, false
			}
			name := scope + base
			if !nodePackageName(name) {
				return nil, false
			}
			out = append(out, name)
		}
	}
	return out, len(out) > 0
}

// A pnpm parent separator can have whitespace on either side. Keep a
// comparator at the start of a range or alternative, and keep >= intact.
func overrideParents(selector string) []string {
	var parts []string
	start := 0
	for i := range len(selector) {
		if selector[i] != '>' || strings.HasPrefix(selector[i:], ">=") {
			continue
		}
		left := strings.TrimSpace(selector[start:i])
		if strings.HasSuffix(left, "@") || strings.HasSuffix(left, "@npm:") || strings.HasSuffix(left, "||") {
			continue
		}
		parts = append(parts, left)
		start = i + 1
	}
	return append(parts, strings.TrimSpace(selector[start:]))
}

// Recognize common tags, npm descriptors and ranges without evaluating
// them. Unknown syntax could hide a second package and must stay unscoped.
const (
	overrideAtom = `v?(?:[0-9]+|[xX*])(?:\.(?:[0-9]+|[xX*])){0,2}(?:-[A-Za-z0-9.-]+)?(?:\+[A-Za-z0-9.-]+)?`
	overrideTerm = `(?:[<>]=?|[=~^])?\s*` + overrideAtom
)

var overrideRange = regexp.MustCompile(`^(?:` +
	`[a-zA-Z][a-zA-Z0-9._-]*|` +
	overrideAtom + `\s+-\s+` + overrideAtom + `|` +
	overrideTerm + `(?:\s+` + overrideTerm + `)*` +
	`)$`)

func overrideVersion(s string) bool {
	if rest, ok := strings.CutPrefix(s, "npm:"); ok {
		s = rest
		if alias, version, found := strings.Cut(s, "@"); found {
			if !nodePackageName(alias) {
				return false
			}
			s = version
		}
	}
	for alternative := range strings.SplitSeq(s, "||") {
		if !overrideRange.MatchString(strings.TrimSpace(alternative)) {
			return false
		}
	}
	return true
}

func nodePackageName(name string) bool {
	if name == "" || len(name) > 214 || manifestfacts.WithholdVersion(name) {
		return false
	}
	scope, base := "", name
	if strings.HasPrefix(name, "@") {
		var ok bool
		if scope, base, ok = strings.Cut(name[1:], "/"); !ok || scope == "" {
			return false
		}
	}
	valid := func(s string) bool {
		return !strings.ContainsFunc(s, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.')
		})
	}
	return base != "" && !slices.Contains([]string{".", ".."}, base) && valid(scope) && valid(base)
}
