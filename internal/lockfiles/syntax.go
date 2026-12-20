package lockfiles

import (
	"path"
	"strings"
)

// InspectSyntax reuses the bounded native npm/NuGet lock reader without running
// ownership or dependency checks. Supported means only the documented syntax
// subset was read; it never establishes a restore result or complete graph.
func InspectSyntax(name string, data []byte) (state, version, reason string) {
	if len(data) > int(DefaultMaxFileBytes) {
		return "unsupported", "", "lockfile-byte-limit"
	}
	ecosystem := ""
	base := path.Base(name)
	if base == "package-lock.json" || base == "npm-shrinkwrap.json" {
		ecosystem = "npm"
	} else if base == "packages.lock.json" || strings.HasPrefix(base, "packages.") && strings.HasSuffix(base, ".lock.json") {
		ecosystem = "nuget"
	} else {
		return "unsupported", "", "unsupported-lockfile-format"
	}
	parsed := parseLock(ecosystem, data)
	return parsed.state, parsed.version, parsed.reason
}
