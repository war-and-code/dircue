package manifestfacts

import (
	"regexp"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
)

const MaxCatalogEntries = 128
const MaxCatalogBytes = 1 << 20

// CatalogEntry is a safely retained literal from a default Gradle catalog.
// Alias uses the same dash/underscore/dot accessor equivalence as Gradle.
type CatalogEntry struct {
	Alias   string `json:"alias"`
	Module  string `json:"module"`
	Version string `json:"version,omitempty"`
}

var catalogAlias = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,255}$`)
var catalogModule = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,255}:[A-Za-z0-9_.-]{1,255}$`)

var catalogVersion = regexp.MustCompile(`^[A-Za-z0-9*\[\](][A-Za-z0-9._+*^~<>=!| (),\[\]-]{0,255}$`)

var credentialVersion = regexp.MustCompile(`(?i)(^|[[:space:]<>=~^|,!(\[])(gh[opusr]_|github_pat_|glpat-|xox[baprs]-|npm_|sk-|AIza[[:alnum:]_-]{20}|(AKIA|ASIA)[A-Z0-9]{16})`)
var versionAssignment = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_-]*\s*=`)

// WithholdVersion excludes assignments, expression tails and recognizable
// credential prefixes from both catalog records and direct version deltas.
func WithholdVersion(s string) bool {
	return strings.ContainsRune(s, ';') || strings.ContainsRune(s, '=') && versionAssignment.MatchString(s) || credentialVersion.MatchString(s)
}

func ValidCatalogEntry(e CatalogEntry) bool {
	return catalogAlias.MatchString(e.Alias) && !strings.ContainsAny(e.Alias, "-_") && catalogModule.MatchString(e.Module) && (e.Version == "" || catalogVersion.MatchString(e.Version) && !WithholdVersion(e.Version))
}
func catalogCost(entries []CatalogEntry) int {
	cost := 0
	for _, e := range entries {
		cost += len(e.Alias) + len(e.Module) + len(e.Version) + 128
	}
	return cost
}
func (f *File) observeCatalog(data []byte) {
	obj, err := declarations.ValidateTOML(data)
	if err != nil {
		f.CatalogStatus = "partial"
		return
	}
	f.CatalogEntries, f.CatalogStatus = catalogLiterals(obj)
	// Mask versions only after selecting the retained literal coordinates.
	f.RemainderSHA256, f.OrderSHA256 = catalogRemainder(obj)
}

func catalogLiterals(obj map[string]any) ([]CatalogEntry, string) {
	libs, ok := obj["libraries"].(map[string]any)
	if !ok && obj["libraries"] != nil {
		return nil, "partial"
	}
	versions, ok := obj["versions"].(map[string]any)
	if !ok && obj["versions"] != nil {
		return nil, "partial"
	}
	keys := make([]string, 0, len(libs))
	aliases := map[string]int{}
	normalize := strings.NewReplacer("-", ".", "_", ".").Replace
	for k := range libs {
		keys = append(keys, k)
		aliases[normalize(k)]++
	}
	slices.Sort(keys)
	status := "complete"
	out := make([]CatalogEntry, 0, min(len(keys), MaxCatalogEntries))
	for _, key := range keys {
		if len(out) == MaxCatalogEntries {
			status = "partial"
			break
		}
		alias := normalize(key)
		if !catalogAlias.MatchString(key) || aliases[alias] != 1 {
			status = "partial"
			continue
		}
		module, version, valid := catalogLiteral(libs[key], versions)
		if !valid {
			status = "partial"
			continue
		}
		out = append(out, CatalogEntry{Alias: alias, Module: module, Version: version})
	}
	slices.SortFunc(out, func(a, b CatalogEntry) int { return strings.Compare(a.Alias, b.Alias) })
	return out, status
}
func catalogLiteral(value any, versions map[string]any) (string, string, bool) {
	module, version := "", ""
	if s, ok := value.(string); ok {
		parts := strings.Split(s, ":")
		if len(parts) != 3 || parts[2] == "" {
			return "", "", false
		}
		module = parts[0] + ":" + parts[1]
		version = parts[2]
	} else {
		obj, ok := value.(map[string]any)
		if !ok {
			return "", "", false
		}
		for key := range obj {
			if key != "module" && key != "group" && key != "name" && key != "version" {
				return "", "", false
			}
		}
		if raw, exists := obj["module"]; exists {
			var yes bool
			module, yes = raw.(string)
			if !yes || obj["group"] != nil || obj["name"] != nil {
				return "", "", false
			}
		} else {
			g, gok := obj["group"].(string)
			a, aok := obj["name"].(string)
			if !gok || !aok {
				return "", "", false
			}
			module = g + ":" + a
		}
		if raw, exists := obj["version"]; exists {
			switch v := raw.(type) {
			case string:
				version = v
			case map[string]any:
				ref, yes := v["ref"].(string)
				if !yes || len(v) != 1 {
					return "", "", false
				}
				version, yes = versions[ref].(string)
				if !yes {
					return "", "", false
				}
			default:
				return "", "", false
			}
			if version == "" {
				return "", "", false
			}
		}
	}
	if !catalogModule.MatchString(module) || version != "" && (!catalogVersion.MatchString(version) || WithholdVersion(version)) {
		return "", "", false
	}
	return module, version, true
}
