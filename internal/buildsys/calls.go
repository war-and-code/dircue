package buildsys

import (
	"regexp"
	"strings"
	"unicode"
)

// calls recognizes balanced command calls with quoted strings and comments.
// It never evaluates variables, control flow, macros, or included files.
type call struct{ name, body string }

func scanCalls(src string, r *Result) []call {
	out := []call{}
	for i := 0; i < len(src); {
		if src[i] == '#' {
			j := i + 1
			if j < len(src) && src[j] == '[' {
				k := j + 1
				for k < len(src) && src[k] == '=' {
					k++
				}
				if k < len(src) && src[k] == '[' {
					close := "]" + strings.Repeat("=", k-j-1) + "]"
					if end := strings.Index(src[k+1:], close); end >= 0 {
						i = k + 1 + end + len(close)
						continue
					}
					r.reason("unterminated_comment")
					break
				}
			}
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		// Do not interpret text inside standalone strings or CMake bracket arguments.
		if src[i] == '"' || src[i] == '\'' {
			quote := src[i]
			i++
			for i < len(src) && src[i] != quote {
				if src[i] == '\\' && i+1 < len(src) {
					i++
				}
				i++
			}
			if i < len(src) {
				i++
			} else {
				r.reason("unterminated_string")
			}
			continue
		}
		if src[i] == '[' {
			j := i + 1
			for j < len(src) && src[j] == '=' {
				j++
			}
			if j < len(src) && src[j] == '[' {
				close := "]" + strings.Repeat("=", j-i-1) + "]"
				if end := strings.Index(src[j+1:], close); end >= 0 {
					i = j + 1 + end + len(close)
				} else {
					r.reason("unterminated_bracket_argument")
					break
				}
				continue
			}
		}
		if !isIdent(src[i]) || src[i] >= '0' && src[i] <= '9' {
			i++
			continue
		}
		start := i
		for i < len(src) && isIdent(src[i]) {
			i++
		}
		name := src[start:i]
		// Method calls are not top-level build-system commands.
		if start > 0 && (src[start-1] == '.' || isIdent(src[start-1])) {
			continue
		}
		j := i
		for j < len(src) && unicode.IsSpace(rune(src[j])) {
			j++
		}
		if j >= len(src) || src[j] != '(' {
			continue
		}
		j++
		bodyStart := j
		depth := 1
		quote := byte(0)
		for j < len(src) && depth > 0 {
			c := src[j]
			if quote != 0 {
				if c == '\\' {
					j += 2
					continue
				}
				if c == quote {
					quote = 0
				}
				j++
				continue
			}
			if c == '"' || c == '\'' {
				quote = c
				j++
				continue
			}
			if c == '[' {
				k := j + 1
				for k < len(src) && src[k] == '=' {
					k++
				}
				if k < len(src) && src[k] == '[' {
					close := "]" + strings.Repeat("=", k-j-1) + "]"
					if end := strings.Index(src[k+1:], close); end >= 0 {
						j = k + 1 + end + len(close)
						continue
					}
					r.reason("unterminated_bracket_argument")
					return out
				}
			}
			if c == '#' {
				for j < len(src) && src[j] != '\n' {
					j++
				}
				continue
			}
			if c == '(' {
				depth++
				if depth > 128 {
					r.reason("syntax_depth_limit")
					return out
				}
			}
			if c == ')' {
				depth--
			}
			j++
		}
		if depth != 0 {
			r.reason("unterminated_call")
			break
		}
		out = append(out, call{strings.ToLower(name), src[bodyStart : j-1]})
		i = j
		if len(out) >= MaxFacts {
			r.reason("call_limit")
			break
		}
	}
	return out
}
func isIdent(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

var argRE = regexp.MustCompile(`"[^"\n]*"|'[^'\n]*'|[^\s,]+`)

func args(s string) []string {
	var clean strings.Builder
	quote := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			clean.WriteByte(c)
			if c == '\\' && i+1 < len(s) {
				i++
				clean.WriteByte(s[i])
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			clean.WriteByte(c)
			continue
		}
		if c == '#' {
			for i < len(s) && s[i] != '\n' {
				i++
			}
			clean.WriteByte(' ')
			continue
		}
		clean.WriteByte(c)
	}
	fields := argRE.FindAllString(clean.String(), -1)
	for i, v := range fields {
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			fields[i] = v[1 : len(v)-1]
		}
	}
	return fields
}
func parseCMake(src string, r *Result) {
	depth := 0
	for _, c := range scanCalls(src, r) {
		switch c.name {
		case "if", "foreach", "while", "function", "macro":
			depth++
		case "endif", "endforeach", "endwhile", "endfunction", "endmacro":
			if depth > 0 {
				depth--
			}
		case "else", "elseif":
		}
		a := args(c.body)
		if len(a) == 0 {
			continue
		}
		condition := ""
		state := "declared"
		if depth > 0 {
			condition = "conditional_or_function"
			state = "conditional"
		}
		switch c.name {
		case "add_library", "add_executable":
			if !safe(a[0]) {
				r.reason("computed_target")
				continue
			}
			if len(a) > 1 && (strings.EqualFold(a[1], "ALIAS") || strings.EqualFold(a[1], "IMPORTED") || len(a) > 2 && strings.EqualFold(a[2], "IMPORTED")) {
				r.reason("alias_or_imported_target")
				continue
			}
			kind := "cmake-executable"
			if c.name == "add_library" {
				kind = "cmake-library"
				if len(a) > 1 {
					switch strings.ToUpper(a[1]) {
					case "STATIC", "SHARED", "INTERFACE", "MODULE", "OBJECT":
						kind += "-" + strings.ToLower(a[1])
					}
				}
			}
			r.add(Fact{Kind: kind, Name: a[0], Condition: condition, State: state})
		case "add_subdirectory":
			if safe(a[0]) {
				r.add(Fact{Kind: "build-subdir", Name: a[0], Condition: condition, State: state})
			} else {
				r.reason("computed_subdir")
			}
		case "target_link_libraries":
			if !safe(a[0]) {
				r.reason("computed_link_target")
				continue
			}
			for _, v := range a[1:] {
				switch strings.ToUpper(v) {
				case "PUBLIC", "PRIVATE", "INTERFACE", "DEBUG", "OPTIMIZED", "GENERAL":
					continue
				}
				if safe(v) {
					r.add(Fact{Kind: "build-link", Name: a[0], Target: v, Condition: condition, State: state})
				} else {
					r.reason("computed_link")
				}
			}
		case "include":
			if !safe(a[0]) {
				r.reason("computed_include")
			} else {
				r.reason("unresolved_include")
			}
		case "project":
			if safe(a[0]) {
				r.add(Fact{Kind: "project", Name: a[0], Condition: condition, State: state})
			} else {
				r.reason("computed_project")
			}
		}
	}
}
func parseMeson(src string, r *Result) {
	for _, c := range scanCalls(src, r) {
		a := args(c.body)
		if len(a) == 0 {
			continue
		}
		raw := strings.TrimSpace(c.body)
		quoted := false
		if len(raw) > 1 && (raw[0] == '\'' || raw[0] == '"') {
			if end := strings.IndexByte(raw[1:], raw[0]); end >= 0 {
				rest := strings.TrimSpace(raw[end+2:])
				quoted = rest == "" || strings.HasPrefix(rest, ",")
			}
		}
		if !quoted || !safe(a[0]) {
			switch c.name {
			case "project", "executable", "library", "static_library", "shared_library", "subdir", "dependency":
				r.reason("computed_" + c.name)
			}
			continue
		}
		switch c.name {
		case "project":
			r.add(Fact{Kind: "project", Name: a[0], State: "conditional"})
		case "executable", "library", "static_library", "shared_library":
			r.add(Fact{Kind: "meson-" + c.name, Name: a[0], State: "conditional"})
		case "subdir":
			r.add(Fact{Kind: "build-subdir", Name: a[0], State: "conditional"})
		case "dependency":
			r.add(Fact{Kind: "external-dependency", Name: a[0], State: "conditional"})
		}
	}
}

var automakeLine = regexp.MustCompile(`^([A-Za-z0-9_]+)\s*(?:\+?=)\s*(.*)$`)

func parseAutomake(src string, r *Result) {
	for _, line := range strings.Split(src, "\n") {
		line = strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
		m := automakeLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		kind := ""
		switch {
		case m[1] == "SUBDIRS":
			kind = "build-subdir"
		case strings.HasSuffix(m[1], "_PROGRAMS"):
			kind = "automake-executable"
		case strings.HasSuffix(m[1], "_LTLIBRARIES"), strings.HasSuffix(m[1], "_LIBRARIES"):
			kind = "automake-library"
		}
		if kind == "" {
			continue
		}
		for _, v := range strings.Fields(m[2]) {
			if safe(v) {
				r.add(Fact{Kind: kind, Name: v, State: "conditional"})
			} else {
				r.reason("computed_assignment")
			}
		}
	}
}
func parseAutoconf(src string, r *Result) {
	// m4's dnl discards the rest of a line. Do not discover calls in it.
	lines := strings.Split(src, "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "dnl ") || strings.TrimSpace(line) == "dnl" {
			lines[i] = ""
		}
	}
	for _, c := range scanCalls(strings.Join(lines, "\n"), r) {
		if c.name != "ac_init" {
			continue
		}
		a := args(c.body)
		if len(a) > 0 {
			n := strings.Trim(a[0], "[]")
			if safe(n) {
				r.add(Fact{Kind: "project", Name: n, State: "conditional"})
			} else {
				r.reason("computed_project")
			}
		}
	}
}
