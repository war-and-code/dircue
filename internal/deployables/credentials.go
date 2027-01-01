package deployables

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/versiontext"
)

const (
	withheldText     = "[value-withheld]"
	withheldState    = "withheld_value"
	dockerTagPattern = `[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}`
)

var (
	embeddedURL  = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"<>]+`)
	dockerDigest = regexp.MustCompile(`@(?:sha256:[0-9a-fA-F]{64}|sha384:[0-9a-fA-F]{96}|sha512:[0-9a-fA-F]{128})$`)
	dockerTag    = regexp.MustCompile(`^` + dockerTagPattern + `$`)
	taggedImage  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*:` + dockerTagPattern + `$`)
	pathVersion  = regexp.MustCompile(`^(?:v?[0-9]+(?:\.[0-9]+){0,2}(?:[-+][A-Za-z0-9.-]+)?|sha(?:256|384|512):[0-9a-fA-F]+)$`)
	getterPrefix = regexp.MustCompile(`^(?:[A-Za-z0-9]+::)+`)
	schemeText   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)
	scpAddress   = regexp.MustCompile(`^[^/\\:@\s]+:[^\s]`)
	hostAndPath  = regexp.MustCompile(`^[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+(?::[0-9]+)?/`)
	gitRevision  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}(?::[A-Za-z0-9._/-]{0,100})?$`)
	imageUser    = regexp.MustCompile(`^[^@/\\\s]*:[^/\\\s]*@[A-Za-z0-9.-]+(?::[0-9]+)?/`)
	fieldName    = regexp.MustCompile(`^[a-z][A-Za-z_-]*$`)
)

// Screen names and evidence as well as references. Parsers can retain
// the same source in more than one field.
func withholdCredentials(defs []Definition) {
	for i := range defs {
		d := &defs[i]
		d.Name = scrubText(d.Name)
		for j := range d.Evidence {
			e := &d.Evidence[j]
			switch {
			case d.Provider == "skaffold" && e.Field == "context":
				e.Value, _ = cleanSource(e.Value, "#")
			case (e.Field == "version" || e.Field == "parent.version" || e.Field == "appVersion" || e.Field == "finalName") && versiontext.Withhold(e.Value):
				e.Value = withheldText
			default:
				e.Value = scrubText(e.Value)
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
				r.Value = scrubText(r.Value)
				ok = r.Value != withheldText
			}
			if !ok {
				r.Qualification = withheldState
			}
			if r.Evidence.Value == original {
				r.Evidence.Value = r.Value
			} else {
				r.Evidence.Value = scrubText(r.Evidence.Value)
			}
		}
	}
}

// scrubText also withholds an image reference such as user:password@host/app. A
// digest or a template after the at sign is not followed by a path.
func scrubText(s string) string {
	if imageUser.MatchString(s) {
		return withheldText
	}
	return scrubURLs(s)
}

func scrubURLs(s string) string {
	if !strings.Contains(s, "://") {
		return s
	}
	cleaned := embeddedURL.ReplaceAllStringFunc(s, func(raw string) string {
		source, _ := cleanSource(raw, "")
		return source
	})
	if len(cleaned) > DefaultStringBytes {
		return withheldText
	}
	return cleaned
}

// Helm usually supplies a bare Docker repository. Use Docker's digest
// rules so nginx@sha256:... cannot be mistaken for an SCP address.
func cleanImageRepository(value string) (string, bool) {
	if scheme, _, found := strings.Cut(value, "://"); value == withheldText || found && schemeText.MatchString(scheme) {
		return cleanSource(value, "")
	}
	repo, ok := cleanSource("docker://"+value, "")
	return strings.TrimPrefix(repo, "docker://"), ok
}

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
	if value == withheldText {
		return withheldText, false
	}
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
	// In a Docker action the digest belongs to the image, even for
	// docker://alpine@sha256:... with no registry or path.
	docker := strings.EqualFold(head[:start], "docker://")
	if docker {
		digest := dockerDigest.FindString(head)
		head = strings.TrimSuffix(head, digest)
		// A malformed digest must not be reinterpreted as an image
		// called "sha256" with the image name discarded as userinfo.
		if at := strings.LastIndexByte(head, '@'); at >= 0 {
			algorithm, _, _ := strings.Cut(head[at+1:], ":")
			switch strings.ToLower(algorithm) {
			case "sha256", "sha384", "sha512":
				return withheldText, false
			}
		}
		suffix = digest + suffix
	}
	end := len(head)
	if i := strings.IndexAny(head[start:], "/\\"); i >= 0 {
		end = start + i
	}
	authority, path := head[start:end], head[end:]
	authority = authority[strings.LastIndexByte(authority, '@')+1:]
	valid := plainAuthority(authority) || authority == "" && strings.EqualFold(head[:start], "file://")
	if docker {
		image := authority
		if path != "" {
			image = path[strings.LastIndexAny(path, "/\\")+1:]
		} else if taggedImage.MatchString(authority) {
			valid = true
		}
		if _, tag, ok := strings.Cut(image, ":"); ok && versiontext.Credential(tag) {
			return withheldText, false
		}
	}
	if versiontext.Credential(authority) || !valid {
		return withheldText, false
	}
	// An unescaped delimiter can split userinfo before the real host.
	// Dotted tokens can themselves look like hostnames. Keep ordinary
	// package versions and image digests in the path.
	if strings.Contains(tail, "@") || strings.Contains(path, "@") && (strings.Contains(authority, ":") || !strings.Contains(authority, ".") ||
		ambiguousPath(path)) {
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

// Only allow recognizable versions and digests after a path segment's
// name. A leading @ can also introduce a package scope.
func ambiguousPath(path string) bool {
	for segment := range strings.FieldsFuncSeq(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if name, suffix, found := strings.Cut(segment, "@"); found && (strings.Contains(name, ":") || strings.Contains(suffix, "@") || name != "" && !pathVersion.MatchString(suffix)) {
			return true
		}
	}
	return false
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
