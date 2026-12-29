package lockfiles

import (
	"path"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
)

// InspectSyntax reuses the bounded native npm/NuGet lock reader without running
// ownership or dependency checks. Supported means only the documented syntax
// subset was read; it never establishes a restore result or complete graph.
func InspectSyntax(name string, data []byte) (state, version, reason string) {
	if len(data) > int(DefaultMaxFileBytes) {
		return "unsupported", "", "lockfile-byte-limit"
	}
	return inspectSyntax(name, data, declarations.ValidateJSON)
}

// InspectResolutionSyntax uses the larger bounded reader only for opt-in maps.
func InspectResolutionSyntax(name string, data []byte) (state, version, reason string) {
	return inspectSyntax(name, data, declarations.ValidateLockJSON)
}

func inspectSyntax(name string, data []byte, decode func([]byte) (map[string]any, error)) (state, version, reason string) {
	ecosystem := ""
	base := path.Base(name)
	if base == "package-lock.json" || base == "npm-shrinkwrap.json" {
		ecosystem = "npm"
	} else if base == "packages.lock.json" || strings.HasPrefix(base, "packages.") && strings.HasSuffix(base, ".lock.json") {
		ecosystem = "nuget"
	} else {
		return "unsupported", "", "unsupported-lockfile-format"
	}
	root, err := decode(data)
	parsed := inspectLockRoot(ecosystem, root, err)
	return parsed.state, parsed.version, parsed.reason
}
