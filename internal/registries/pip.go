package registries

import (
	"bytes"
	"path"
	"strings"
)

// pipWord accepts a single literal argument. It intentionally rejects escapes,
// shell substitutions and ambiguous quoting rather than approximating a shell.
func pipWord(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	if raw[0] == '\'' || raw[0] == '"' {
		if len(raw) < 2 || raw[len(raw)-1] != raw[0] {
			return "", false
		}
		raw = raw[1 : len(raw)-1]
	}
	if strings.ContainsAny(raw, " \t\r\n\\'\"`") {
		return "", false
	}
	return raw, true
}

func pipEndpoint(c *Configuration, scope, raw string) {
	value, ok := pipWord(raw)
	if !ok {
		c.omit("unsupported_pip_value")
		return
	}
	c.add(qualify(c, Declaration{Section: "pipIndex", Operation: "add", Semantics: "declared", Applicability: "unresolved", Scope: label(scope, "name"), Endpoint: endpoint(value)}))
}

func pipRequirements(c *Configuration, content []byte) []string {
	var includes []string
	for _, raw := range bytes.Split(content, []byte("\n")) {
		if len(raw) > MaxNPMLineBytes {
			c.fail("pip_line_limit", "incomplete")
			return nil
		}
		line := strings.TrimSpace(string(raw))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// A comment begins only after whitespace; '#' inside a URL is a fragment.
		if i := strings.Index(line, " #"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		key, value, eq := strings.Cut(fields[0], "=")
		if eq {
			if len(fields) != 1 {
				value = ""
			}
		} else if len(fields) == 2 {
			value = fields[1]
		} else {
			value = ""
		}

		switch strings.TrimSpace(key) {
		case "--index-url", "-i":
			pipEndpoint(c, "index-url", value)
		case "--extra-index-url":
			pipEndpoint(c, "extra-index-url", value)
		case "-r", "--requirement", "-c", "--constraint":
			v, ok := pipWord(value)
			if !ok || strings.ContainsAny(v, "$%?#:") || path.IsAbs(v) || strings.Contains(v, "\\") {
				c.omit("unsupported_pip_include")
				continue
			}
			target := path.Clean(path.Join(path.Dir(c.Path), v))
			if !safePath(target) || target == ".." || strings.HasPrefix(target, "../") {
				c.omit("unsupported_pip_include")
				continue
			}
			includes = append(includes, target)
		default:
			if strings.HasPrefix(line, "--index-url") || strings.HasPrefix(line, "--extra-index-url") || strings.HasPrefix(line, "--requirement") || strings.HasPrefix(line, "--constraint") || strings.HasPrefix(line, "-r") || strings.HasPrefix(line, "-c") || strings.HasPrefix(line, "-i") {
				c.omit("unsupported_pip_syntax")
			}
		}
	}
	return includes
}

func parsePipConfig(c *Configuration, content []byte) {
	section := ""
	for _, raw := range bytes.Split(content, []byte("\n")) {
		if len(raw) > MaxNPMLineBytes {
			c.fail("pip_line_limit", "incomplete")
			return
		}
		line := strings.TrimSpace(string(raw))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key != "index-url" && key != "extra-index-url" {
			continue
		}
		switch section {
		case "global", "install", "download", "wheel":
			pipEndpoint(c, section+" "+key, value)
		default:
			c.omit("unsupported_pip_section")
		}
	}
}
