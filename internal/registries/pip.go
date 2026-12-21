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
	for raw := range bytes.SplitSeq(content, []byte("\n")) {
		if len(raw) > MaxNPMLineBytes {
			c.fail("pip_line_limit", "incomplete")
			return nil
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '-' {
			continue
		}
		line := string(trimmed)
		// A comment begins only after whitespace; '#' inside a URL is a fragment.
		for i := 1; i < len(line); i++ {
			if line[i] == '#' && (line[i-1] == ' ' || line[i-1] == '\t') {
				line = strings.TrimSpace(line[:i])
				break
			}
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
		case "--find-links", "-f", "--no-index":
			c.omit("unsupported_pip_source_option")
			c.DeclarationCountComplete = false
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
			if len(includes) >= maxPipIncludes {
				c.omit("pip_include_limit")
				c.DeclarationCountComplete = false
				continue
			}
			includes = append(includes, target)
		default:
			if strings.HasPrefix(line, "--find-links") || strings.HasPrefix(line, "--no-index") || strings.HasPrefix(line, "-f") {
				c.omit("unsupported_pip_source_option")
				c.DeclarationCountComplete = false
			} else if strings.HasPrefix(line, "--index-url") || strings.HasPrefix(line, "--extra-index-url") || strings.HasPrefix(line, "--requirement") || strings.HasPrefix(line, "--constraint") || strings.HasPrefix(line, "-r") || strings.HasPrefix(line, "-c") || strings.HasPrefix(line, "-i") {
				c.omit("unsupported_pip_syntax")
			}
		}
	}
	return includes
}

func parsePipConfig(c *Configuration, content []byte) {
	section := ""
	key := ""
	indent := 0
	var values []string
	flush := func() {
		if key == "find-links" || key == "no-index" {
			c.omit("unsupported_pip_source_option")
			c.DeclarationCountComplete = false
		} else if key == "index-url" || key == "extra-index-url" {
			if section != "global" && section != "install" && section != "download" && section != "wheel" {
				c.omit("unsupported_pip_section")
			} else if len(values) == 0 || key == "index-url" && len(values) != 1 {
				c.omit("unsupported_pip_value")
			} else {
				for _, value := range values {
					pipEndpoint(c, section+" "+key, value)
				}
			}
		}
		key, values = "", nil
	}
	seen := make(map[string]bool)
	for raw := range bytes.SplitSeq(content, []byte("\n")) {
		if len(raw) > MaxNPMLineBytes {
			c.fail("pip_line_limit", "incomplete")
			return
		}
		line := strings.TrimSpace(string(raw))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		leading := len(raw) - len(bytes.TrimLeft(raw, " \t"))
		if key != "" && leading > indent {
			values = append(values, line)
			continue
		}
		flush()
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		separator := strings.IndexAny(line, "=:")
		if separator < 0 {
			c.omit("unsupported_pip_syntax")
			continue
		}
		key = strings.ToLower(strings.TrimSpace(line[:separator]))
		if key == "" || section == "" || strings.ContainsAny(key, " \t[]") {
			c.omit("unsupported_pip_syntax")
			key = ""
			continue
		}
		indent = leading
		if seen[section+"\x00"+key] {
			c.omit("unsupported_pip_duplicate_option")
		}
		seen[section+"\x00"+key] = true
		if value := strings.TrimSpace(line[separator+1:]); value != "" {
			values = append(values, value)
		}
	}
	flush()
}
