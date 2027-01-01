// Package versiontext screens untrusted version strings before retention.
package versiontext

import (
	"regexp"
	"strings"
)

// SemVer identifiers can begin after a prerelease, build or dot separator.
// Keep the short sk- prefix at ordinary token boundaries to allow e.g. 1.0-sk-lang.
const tokenStart = `(^|[[:space:]<>=~^|,!(\['"])`

var credentialVersion = regexp.MustCompile(`(?i)` + tokenStart + `(npm_|sk-)|(` + tokenStart + `|[.+-])(gh[opusr]_|github_pat_|glpat-|xox[baprs]-|AIza[[:alnum:]_-]{20}|(AKIA|ASIA)[A-Z0-9]{16})`)
var versionAssignment = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_-]*\s*=`)

// Withhold excludes assignments, expression tails and recognizable
// credential prefixes from version observations.
func Withhold(s string) bool {
	if s == "" {
		return false
	}
	return strings.ContainsRune(s, ';') || strings.ContainsRune(s, '=') && versionAssignment.MatchString(s) || credentialVersion.MatchString(s)
}

// Credential reports only recognizable credential prefixes. Use it for text
// such as an environment marker, where an assignment sign is ordinary syntax.
func Credential(s string) bool { return credentialVersion.MatchString(s) }

// JVMVersion isolates the version from a Maven or Gradle coordinate. A group
// or artifact ID can itself start with a token-like prefix.
func JVMVersion(coordinate string) string {
	_, rest, _ := strings.Cut(coordinate, ":")
	_, version, _ := strings.Cut(rest, ":")
	return version
}
