package resolution

import (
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
		if part = strings.TrimSpace(part); part == "" {
			return nil, false
		}
		// Yarn separates parents with "/", and scoped names contain one.
		for part != "" {
			var name string
			if strings.HasPrefix(part, "@") {
				scope, rest, ok := strings.Cut(part, "/")
				if !ok {
					return nil, false
				}
				name, part, _ = strings.Cut(rest, "/")
				base, _, _ := strings.Cut(name, "@")
				if strings.Contains(name, "@") && part != "" {
					return nil, false
				}
				name = scope + "/" + base
			} else {
				name, part, _ = strings.Cut(part, "/")
				if name == "**" && part != "" {
					continue
				}
				base, _, versioned := strings.Cut(name, "@")
				if versioned && part != "" {
					// A descriptor can contain slashes of its own.
					return nil, false
				}
				name = base
			}
			if !nodePackageName(name) {
				return nil, false
			}
			out = append(out, name)
		}
	}
	return out, len(out) > 0
}

// overrideParents splits a pnpm selector such as "a@>=1 <2>b". A ">" that
// follows a space, "|" or "@" begins a version range, as in pnpm's own reader.
func overrideParents(selector string) []string {
	var parts []string
	start := 0
	for i := 1; i < len(selector); i++ {
		if selector[i] == '>' && !strings.ContainsRune(" |@", rune(selector[i-1])) {
			parts = append(parts, selector[start:i])
			start = i + 1
		}
	}
	return append(parts, selector[start:])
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
