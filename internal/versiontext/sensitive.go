package versiontext

import "regexp"

var (
	// A URL with user information, a query or a fragment.
	sensitiveURL = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"'<>]*[@?#]`)
	// The text user:password@ outside a URL, for example in a network share.
	sensitiveUser = regexp.MustCompile(`[^/\\\s"']:[^/\\\s"']*@`)
	// A query without a scheme. A bare question mark is an MSBuild wildcard.
	sensitiveQuery = regexp.MustCompile(`[?&][A-Za-z_][A-Za-z0-9_.-]*=`)
	// A token of a known kind at its usual length. Names and cultures such as
	// sk-SK share the short prefixes that versions are screened for.
	sensitiveToken = regexp.MustCompile(`(^|[^A-Za-z0-9])(gh[opusr]_[A-Za-z0-9]{20}|github_pat_[A-Za-z0-9_]{20}|glpat-[A-Za-z0-9_-]{20}|xox[baprs]-[A-Za-z0-9-]{20}|AIza[A-Za-z0-9_-]{30}|(AKIA|ASIA)[A-Z0-9]{16}|npm_[A-Za-z0-9]{30}|sk-([a-z]+-)?[A-Za-z0-9]{20})`)
)

// Sensitive reports whether project file text other than a version has a part
// that commonly holds a credential. Plain paths, identifiers, expressions and
// URLs without those parts are ordinary.
func Sensitive(s string) bool {
	return sensitiveURL.MatchString(s) || sensitiveUser.MatchString(s) || sensitiveQuery.MatchString(s) || sensitiveToken.MatchString(s)
}
