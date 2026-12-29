package forest

import (
	"net/url"
	"os"
	"path"
	"strings"
	"unicode"
)

// StripCredentials removes userinfo from a Git remote URL before output.
// It handles:
//   - Standard URL forms: https://user:token@host/path → https://host/path
//   - SCP-like forms: git@host:org/repo.git → host:org/repo.git
//   - Query strings and fragments are dropped.
//
// Malformed or ambiguous credential-bearing strings are redacted.
func StripCredentials(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return rawURL
	}

	if strings.IndexFunc(rawURL, unicode.IsControl) >= 0 {
		return "[redacted]"
	}

	// SCP-like form: git@host:path or user@host:path.
	// Detected by: no scheme, contains exactly one '@' before a ':', and
	// the ':' follows the '@' without a '//' prefix.
	if !strings.Contains(rawURL, "://") {
		if q := strings.IndexAny(rawURL, "?#"); q >= 0 {
			rawURL = rawURL[:q]
		}
		if strings.Count(rawURL, "@") > 1 {
			return "[redacted]"
		}
		if at := strings.IndexByte(rawURL, '@'); at >= 0 {
			rest := rawURL[at+1:]
			// Must have a ':' for the SCP separator.
			if colon := strings.IndexByte(rest, ':'); colon >= 0 {
				host := rest[:colon]
				pathPart := rest[colon+1:]
				if host == "" || strings.ContainsAny(host, "/\\ ") || pathPart == "" {
					return "[redacted]"
				}
				return host + ":" + pathPart
			}
		}
		if strings.Contains(rawURL, "@") {
			return "[redacted]"
		}
		return rawURL
	}

	// Standard URL: parse and strip userinfo.
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return "[redacted]"
	}
	// Drop userinfo.
	u.User = nil
	// Drop query and fragment.
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u.String()
}

// StripRemoteURL applies StripCredentials to a single remote URL value read
// from a Git config file.
func StripRemoteURL(value string) string {
	return StripCredentials(value)
}

// mercurialRemotes reads only static network defaults. Includes, aliases,
// local filesystem paths and interpolation are intentionally not resolved.
func mercurialRemotes(root *os.Root, dir string) []Remote {
	data, err := readSmallFile(root, path.Join(dir, ".hg/hgrc"), 64<<10)
	if err != nil {
		return nil
	}
	remotes := map[string]string{}
	inPaths := false
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inPaths = line == "[paths]"
			continue
		}
		if !inPaths {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key != "default" && key != "default-push" {
			continue
		}
		delete(remotes, key)
		stripped := StripCredentials(value)
		u, err := url.Parse(stripped)
		if err == nil && u.Hostname() != "" && (u.Scheme == "https" || u.Scheme == "http" || u.Scheme == "ssh") {
			remotes[key] = stripped
		}
	}
	out := []Remote{}
	for _, name := range []string{"default", "default-push"} {
		if value, ok := remotes[name]; ok {
			out = append(out, Remote{Name: name, URL: &value})
		}
	}
	return out
}
