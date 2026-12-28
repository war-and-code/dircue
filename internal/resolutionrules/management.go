package resolutionrules

import "strings"

// The producer and saved-map reader apply the same per-unit limits.
const (
	MaxManagementDeclarations = 65536
	MaxManagementCandidates   = 100000
)

// MavenCoordinatePart returns an empty string for nonliteral coordinate fields.
func MavenCoordinatePart(value string, version bool) string {
	if value != strings.TrimSpace(value) || strings.ContainsAny(value, ":$[](),*?") {
		return ""
	}
	if version && (strings.EqualFold(value, "LATEST") || strings.EqualFold(value, "RELEASE")) {
		return ""
	}
	return value
}
