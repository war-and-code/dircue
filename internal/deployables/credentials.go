package deployables

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/war-and-code/dircue/internal/versiontext"
)

const (
	withheldText  = "[value-withheld]"
	withheldState = "withheld_value"
)

var (
	embeddedUserinfo = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\\?#\s"'<>]*@`)
	getterPrefix     = regexp.MustCompile(`^(?:[A-Za-z0-9]+::)+`)
	schemeText       = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)
	scpAddress       = regexp.MustCompile(`^[^/\\:@\s]+:[^\s]`)
	hostAndPath      = regexp.MustCompile(`^[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+(?::[0-9]+)?/`)
	gitRevision      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}(?::[A-Za-z0-9._/-]{0,100})?$`)
	fieldName        = regexp.MustCompile(`^[a-z][A-Za-z_-]*$`)
)

// withholdCredentials screens every value a parser returned, so a new parser
// can't skip it. A value that is not a source keeps all of its text except the
// userinfo of an embedded URL.
func withholdCredentials(defs []Definition) {
	for i := range defs {
		d := &defs[i]
		d.Name = scrubURLs(d.Name)
		for j := range d.Evidence {
			e := &d.Evidence[j]
			switch {
			case d.Provider == "skaffold" && e.Field == "context":
				e.Value, _ = cleanSource(e.Value, "#")
			case (e.Field == "version" || e.Field == "parent.version" || e.Field == "appVersion" || e.Field == "finalName") && versiontext.Withhold(e.Value):
				e.Value = withheldText
			default:
				e.Value = scrubURLs(e.Value)
			}
		}
		for j := range d.References {
			r := &d.References[j]
			original, ok := r.Value, true
			switch r.Kind {
			case "module_source":
				r.Value, ok = cleanSource(r.Value, "?ref=")
			case "build_context":
				r.Value, ok = cleanSource(r.Value, "#")
			case "code_uri":
				r.Value, ok = cleanSource(r.Value, "")
			case "chart_dependency", "include":
				r.Value, ok = cleanField(r.Value)
			default:
				r.Value = scrubURLs(r.Value)
			}
			if !ok {
				r.Qualification = withheldState
			}
			if r.Evidence.Value == original {
				r.Evidence.Value = r.Value
			} else {
				r.Evidence.Value = scrubURLs(r.Evidence.Value)
			}
		}
	}
}

func scrubURLs(s string) string { return embeddedUserinfo.ReplaceAllString(s, "$1") }

// cleanField handles the "name:value" text that a list of maps produces.
func cleanField(s string) (string, bool) {
	name, value, ok := strings.Cut(s, ":")
	if !ok || !fieldName.MatchString(name) || strings.HasPrefix(value, "//") {
		return cleanSource(s, "")
	}
	switch name {
	case "repository", "remote", "component":
		value, ok = cleanSource(value, "")
	case "version":
		if versiontext.Withhold(value) {
			value, ok = withheldText, false
		}
	case "inputs":
		// These are arguments, and any of them can be a secret.
		value, ok = withheldText, false
	default:
		value = scrubURLs(value)
	}
	return name + ":" + value, ok
}

// cleanSource removes userinfo, query and fragment from a remote source. The
// revision mark names the one place where that kind of source can hold a Git
// revision, which is kept. Other text is unchanged. It withholds a value when
// it cannot tell which part is a credential.
func cleanSource(value, revision string) (string, bool) {
	if value == "." || strings.HasPrefix(value, "./") || strings.HasPrefix(value, "../") {
		return scrubURLs(value), true
	}
	prefix := getterPrefix.FindString(value)
	head, suffix, tail := value[len(prefix):], "", ""
	if i := strings.IndexAny(head, "?#"); i >= 0 {
		head, tail = head[:i], head[i:]
		suffix = revisionSuffix(tail, revision)
	}
	start := 0
	if i := strings.Index(head, "://"); i >= 0 {
		if !schemeText.MatchString(head[:i]) {
			return withheldText, false
		}
		start = i + len("://")
	} else if strings.HasPrefix(head, "//") {
		start = len("//")
	}
	if start == 0 {
		at := strings.LastIndexByte(head, '@')
		if at > 0 && !strings.ContainsAny(head[:at], "/\\") && (scpAddress.MatchString(head[at+1:]) || hostAndPath.MatchString(head[at+1:]) && !strings.Contains(head[:at], ":")) {
			return prefix + head[at+1:] + suffix, true
		}
		if passwordText(head) {
			return withheldText, false
		}
		return prefix + head + suffix, true
	}
	end := len(head)
	if i := strings.IndexAny(head[start:], "/\\"); i >= 0 {
		end = start + i
	}
	authority, path := head[start:end], head[end:]
	authority = authority[strings.LastIndexByte(authority, '@')+1:]
	if !plainAuthority(authority) && !(authority == "" && strings.EqualFold(head[:start], "file://")) {
		return withheldText, false
	}
	// An unescaped "/", "?" or "#" in a password ends the authority early. The
	// real host then follows a later "@".
	if strings.Contains(path+tail, "@") && (strings.Contains(authority, ":") || !strings.Contains(authority, ".")) || passwordText(path) {
		return withheldText, false
	}
	return prefix + head[:start] + authority + path + suffix, true
}

func revisionSuffix(tail, mark string) string {
	query, revision, _ := strings.Cut(tail, "#")
	switch mark {
	case "":
		return ""
	case "?ref=":
		values, err := url.ParseQuery(strings.TrimPrefix(query, "?"))
		if err != nil {
			return ""
		}
		revision = values.Get("ref")
	}
	if !gitRevision.MatchString(revision) || versiontext.Withhold(revision) {
		return ""
	}
	return mark + revision
}

// passwordText finds "user:password@" at the start of any path segment.
func passwordText(s string) bool {
	for segment := range strings.FieldsFuncSeq(s, func(r rune) bool { return r == '/' || r == '\\' }) {
		if at := strings.LastIndexByte(segment, '@'); at >= 0 && strings.Contains(segment[:at], ":") {
			return true
		}
	}
	return false
}

func plainAuthority(s string) bool {
	if s == "" || len(s) > 260 {
		return false
	}
	if dynamic(s) {
		return true
	}
	if strings.ContainsAny(s, "% \t\r\n") {
		return false
	}
	port := ""
	if i := strings.LastIndexByte(s, ':'); i > strings.LastIndexByte(s, ']') {
		port = s[i+1:]
		s = s[:i]
	}
	return s != "" && strings.Trim(port, "0123456789") == ""
}
