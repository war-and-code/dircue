package versiontext

import "regexp"

var (
	// A URL with user information, a query or a fragment.
	sensitiveURL = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"'<>]*[@?#]`)
	// The text user:password@ outside a URL, for example in a network share.
	sensitiveUser = regexp.MustCompile(`[^/\\\s"']:[^/\\\s"']*@`)
	// A query without a scheme. A bare question mark is an MSBuild wildcard.
	sensitiveQuery = regexp.MustCompile(`[?&][A-Za-z_][A-Za-z0-9_.-]*=`)
)

// SensitiveURL reports whether text has a URL with a part that commonly holds a
// credential. Use it where a colon and an at sign are ordinary, for example in
// group:name:version@type.
func SensitiveURL(s string) bool { return sensitiveURL.MatchString(s) }

// Sensitive reports whether project file text other than a version has a part
// that commonly holds a credential. Plain paths, identifiers, expressions and
// URLs without those parts are ordinary.
func Sensitive(s string) bool {
	return SensitiveURL(s) || sensitiveUser.MatchString(s) || sensitiveQuery.MatchString(s)
}
