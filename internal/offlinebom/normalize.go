package offlinebom

import (
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/manifestfacts"
	"github.com/war-and-code/dircue/v2/internal/packageevidence"
)

// NormalizePURL supports identities used by the offline comparison adapters.
// Unknown qualifiers are withheld rather than silently discarded: they can
// contain credentials or change the identity represented by the producer.
func NormalizePURL(value string) (normalized, ecosystem, key, version string, ok bool) {
	if len(value) > 4096 || !strings.HasPrefix(value, "pkg:") || strings.Contains(value, "#") {
		return
	}
	base, query, hasQuery := strings.Cut(value, "?")
	typ, body, found := strings.Cut(strings.TrimPrefix(base, "pkg:"), "/")
	if !found {
		return
	}
	if typ == "" || len(typ) > 64 || typ[0] < 'a' || typ[0] > 'z' || strings.Trim(typ, "abcdefghijklmnopqrstuvwxyz0123456789.+-") != "" {
		return
	}
	coordinate := body
	if at := strings.LastIndex(body, "@"); at >= 0 {
		// An npm scope is the only permitted @ in an unversioned coordinate.
		if at > 0 {
			coordinate, version = body[:at], body[at+1:]
			if version == "" {
				return "", "", "", "", false
			}
		}
	}
	parts := strings.Split(coordinate, "/")
	for i, part := range parts {
		decoded, err := url.PathUnescape(part)
		if err != nil || !safeAtom(decoded) || decoded == "." || decoded == ".." || strings.Contains(decoded, "/") {
			return "", "", "", "", false
		}
		parts[i] = decoded
	}
	if version != "" {
		v, err := url.PathUnescape(version)
		if err != nil || !safeVersion(v, typ) {
			return "", "", "", "", false
		}
		version = v
	}
	switch typ {
	case "maven":
		if len(parts) != 2 || strings.ContainsAny(strings.Join(parts, ""), "@") {
			return "", "", "", "", false
		}
		key = parts[0] + ":" + parts[1]
	case "npm":
		unscoped := len(parts) == 1 && simpleName(parts[0], "._-")
		scope, hasScope := strings.CutPrefix(parts[0], "@")
		scoped := len(parts) == 2 && hasScope && simpleName(scope, "._-") &&
			!manifestfacts.WithholdVersion(scope) && simpleName(parts[1], "._-")
		if !unscoped && !scoped {
			return "", "", "", "", false
		}
		key = strings.Join(parts, "/")
	case "nuget", "pypi", "cargo":
		if len(parts) != 1 || !simpleName(parts[0], "._-") {
			return "", "", "", "", false
		}
		key = flatName(typ, parts[0])
		parts[0] = key
	default:
		// Go module paths and other safe inventory types retain the full path.
		if strings.Contains(strings.Join(parts, ""), "@") {
			return "", "", "", "", false
		}
		key = strings.Join(parts, "/")
	}
	if hasQuery {
		pairs := strings.Split(query, "&")
		for _, pair := range pairs {
			_, value, _ := strings.Cut(pair, "=")
			if manifestfacts.WithholdVersion(value) {
				return "", "", "", "", false
			}
		}
		switch typ {
		case "maven":
			if _, _, good := packageevidence.MavenQualifiers(query); !good {
				return "", "", "", "", false
			}
			pairs = slices.DeleteFunc(pairs, func(pair string) bool { return pair == "type=jar" })
		case "golang":
			if !safeGoQualifiers(pairs) {
				return "", "", "", "", false
			}
			pairs = slices.DeleteFunc(pairs, func(pair string) bool { return pair == "type=module" })
		case "nuget", "npm", "pypi", "cargo":
			return "", "", "", "", false
		default:
			if !safeGenericQualifiers(pairs) {
				return "", "", "", "", false
			}
		}
		slices.Sort(pairs)
		query = strings.Join(pairs, "&")
		hasQuery = query != ""
	}
	for i, part := range parts {
		parts[i] = encodePart(part)
	}
	normalized = "pkg:" + typ + "/" + strings.Join(parts, "/")
	if version != "" {
		normalized += "@" + encodePart(version)
	}
	if hasQuery {
		normalized += "?" + query
	}
	if len(normalized) > 4096 || len(key) > 1024 || len(version) > 256 {
		return "", "", "", "", false
	}
	return normalized, typ, key, version, true
}

func flatName(ecosystem, name string) string {
	switch ecosystem {
	case "pypi":
		return manifestfacts.PythonKey(name)
	case "cargo":
		return strings.ReplaceAll(strings.ToLower(name), "_", "-")
	default: // NuGet
		return strings.ToLower(name)
	}
}

// Compare producer fields to the decoded key. A grouped Go module may
// split its path at any slash, including before a multi-part name like lib/v2.
func matchesComponentName(ecosystem, key, group, name string) bool {
	switch ecosystem {
	case "maven":
		namespace, artifact, _ := strings.Cut(key, ":")
		return name == artifact && (group == "" || group == namespace)
	case "nuget", "pypi", "cargo":
		return group == "" && safeAtom(name) && simpleName(name, "._-") && flatName(ecosystem, name) == key
	case "golang":
		if group != "" {
			return len(group)+1+len(name) == len(key) && group+"/"+name == key
		}
	case "npm":
		if group != "" {
			scope, _, scoped := strings.Cut(key, "/")
			if !scoped || group != scope {
				return false
			}
		}
	}
	return name == key || name == path.Base(key)
}

func simpleName(s, punctuation string) bool {
	return s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"+punctuation) == "" && s != "." && s != ".."
}

func safeVersion(s, typ string) bool {
	if len(s) > 256 || strings.ContainsAny(s, "/@") {
		return false
	}
	if safeAtom(s) {
		return true
	}
	if typ == "deb" || typ == "rpm" {
		epoch, version, found := strings.Cut(s, ":")
		return found && epoch != "" && strings.Trim(epoch, "0123456789") == "" && safeAtom(version)
	}
	if typ != "oci" && typ != "docker" {
		return false
	}
	alg, value, found := strings.Cut(s, ":")
	size := map[string]int{"sha256": 64, "sha384": 96, "sha512": 128}[alg]
	return found && size > 0 && len(value) == size && strings.Trim(value, "0123456789abcdefABCDEF") == ""
}

func safeGoQualifiers(pairs []string) bool {
	seen := map[string]bool{}
	for _, pair := range pairs {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || seen[key] {
			return false
		}
		switch key {
		case "type":
			if value != "module" {
				return false
			}
		case "goarch", "goos":
			if len(value) == 0 || len(value) > 32 || strings.Trim(value, "abcdefghijklmnopqrstuvwxyz0123456789") != "" {
				return false
			}
		default:
			return false
		}
		seen[key] = true
	}
	return true
}

func safeGenericQualifiers(pairs []string) bool {
	seen := map[string]bool{}
	for _, pair := range pairs {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || seen[key] || len(value) > 128 || !simpleName(value, "._+-") {
			return false
		}
		// These literal qualifiers cannot carry URLs, user information or paths.
		switch key {
		case "arch", "distro", "epoch":
		default:
			return false
		}
		seen[key] = true
	}
	return true
}

func encodePart(s string) string { return strings.ReplaceAll(url.PathEscape(s), "@", "%40") }

func safeAtom(s string) bool {
	if s == "" || len(s) > 512 || !utf8.ValidString(s) || manifestfacts.WithholdVersion(s) || packageevidence.SafeText(s) == "" || strings.ContainsAny(s, ":%?#\\=") {
		return false
	}
	for _, c := range s {
		if unicode.IsSpace(c) || unicode.IsControl(c) {
			return false
		}
	}
	return true
}

func safeText(s string) string {
	if s == "" || len(s) > 256 || strings.TrimSpace(s) != s || manifestfacts.WithholdVersion(s) || packageevidence.SafeText(s) == "" || strings.ContainsAny(s, "/@:%?#\\=") {
		return ""
	}
	for _, c := range s {
		if unicode.IsControl(c) {
			return ""
		}
	}
	return s
}

// Only scoped tool identifiers may contain @ and /. Screen both segments
// independently so neither delimiter can hide a credential prefix.
func safeGeneratorName(group, name string) string {
	if strings.HasPrefix(group, "@") && !strings.HasPrefix(name, "@") {
		if len(group)+1+len(name) > 256 {
			return ""
		}
		name = group + "/" + name
	}
	if !strings.HasPrefix(name, "@") {
		return safeText(name)
	}
	if len(name) > 256 || strings.Contains(name, "..") {
		return ""
	}
	scope, tool, ok := strings.Cut(name, "/")
	if !ok || strings.HasPrefix(group, "@") && group != scope {
		return ""
	}
	for _, part := range []string{scope[1:], tool} {
		if !simpleName(part, "._-") || safeText(part) == "" {
			return ""
		}
	}
	return name
}

func validNestedLocation(nested, outer string) bool {
	switch strings.ToLower(path.Ext(outer)) {
	case ".jar", ".war", ".ear":
		return strings.HasPrefix(nested, outer+"/") || strings.HasPrefix(nested, outer+"!/")
	default:
		return false
	}
}

func cleanLocation(s string, virtualRoot bool) (string, bool) {
	if virtualRoot {
		s = strings.TrimPrefix(s, "/")
	}
	if s == "" || len(s) > 4096 || strings.HasPrefix(s, "/") || manifestfacts.WithholdVersion(s) || packageevidence.SafeText(s) == "" || strings.ContainsAny(s, "@:%?#\\=") {
		return "", false
	}
	for _, c := range s {
		if unicode.IsControl(c) {
			return "", false
		}
	}
	for _, part := range strings.Split(s, "/") {
		if part == ".." || manifestfacts.WithholdVersion(part) {
			return "", false
		}
	}
	s = path.Clean(s)
	return s, s != "." && s != ".." && !strings.HasPrefix(s, "../")
}
