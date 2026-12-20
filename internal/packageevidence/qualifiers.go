package packageevidence

import "strings"

// MavenQualifiers accepts only bounded literal type and classifier fields.
// Other query parameters may encode private endpoints or credentials.
// Empty and duplicate fields are ambiguous, even if their values agree.
func MavenQualifiers(query string) (typ, classifier string, ok bool) {
	for pair := range strings.SplitSeq(query, "&") {
		key, value, found := strings.Cut(pair, "=")
		if !found || value == "" || len(value) > 64 || strings.Trim(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-_") != "" {
			return "", "", false
		}
		switch {
		case key == "type" && typ == "":
			typ = value
		case key == "classifier" && classifier == "":
			classifier = value
		default:
			return "", "", false
		}
	}
	if typ == "" {
		typ = "jar"
	}
	return typ, classifier, true
}
