package resolutionrules

import (
	"path"
	"strconv"
	"strings"
)

// NuGetProjectLockName returns NuGet's project-specific lock file name. NuGet
// replaces spaces in the project name with underscores (SDK 10.0.401 restore
// check).
func NuGetProjectLockName(manifest string) string {
	name := strings.TrimSuffix(path.Base(manifest), path.Ext(manifest))
	return "packages." + strings.ReplaceAll(name, " ", "_") + ".lock.json"
}

// LiteralNuGetID reports whether an ID is within the supported literal subset.
func LiteralNuGetID(s string) bool {
	if s == "" || len(s) > 100 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// PlainNuGetVersion accepts three canonical, nonnegative System.Version components.
func PlainNuGetVersion(version string) bool {
	if len(version) < 5 || len(version) > 32 {
		return false
	}
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if len(part) > 1 && part[0] == '0' {
			return false
		}
		if _, err := strconv.ParseUint(part, 10, 31); err != nil {
			return false
		}
	}
	return true
}

// NuGetRequestComparison compares only supported minimum-version requests.
func NuGetRequestComparison(version, request string) string {
	if !PlainNuGetVersion(version) {
		return "indeterminate"
	}
	// NuGet represents a bare minimum version as [version, ) in both supported lock formats.
	if len(request) < 5 || request[0] != '[' || request[len(request)-1] != ')' {
		return "indeterminate"
	}
	parts := strings.Split(request[1:len(request)-1], ",")
	if len(parts) != 2 || strings.TrimSpace(parts[1]) != "" {
		return "indeterminate"
	}
	lower := strings.TrimSpace(parts[0])
	if !PlainNuGetVersion(lower) {
		return "indeterminate"
	}
	if lower == version {
		return "match"
	}
	return "different"
}

// NuGetCentralInput chooses the nearest retained central input. A known-missing
// import cannot shadow an existing ancestor; unavailable inputs can.
func NuGetCentralInput(project string, present func(string) bool) string {
	for dir := path.Dir(project); ; dir = path.Dir(dir) {
		candidate := path.Join(dir, "Directory.Packages.props")
		if present(candidate) {
			return candidate
		}
		if dir == "." {
			return ""
		}
	}
}
