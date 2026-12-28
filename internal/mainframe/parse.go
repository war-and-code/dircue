package mainframe

import (
	"path"
	"regexp"
	"strings"
)

var cobolToken = regexp.MustCompile(`'[^'\r\n]*'|"[^"\r\n]*"|[A-Za-z][A-Za-z0-9_-]*|[.]`)
var jclStatement = regexp.MustCompile(`(?i)^//([A-Za-z0-9@$#_-]+)\s+(JOB|EXEC|DD)\b(.*)$`)

var literalName = regexp.MustCompile(`^[A-Za-z0-9@$#_-]{1,128}$`)
var datasetName = regexp.MustCompile(`^[A-Za-z0-9@$#_.-]+(?:\([A-Za-z0-9@$#_-]{1,8}\))?$`)

func literalDataset(s string) bool { return len(s) <= 256 && datasetName.MatchString(s) }

func parse(name string, data []byte) []declaration {
	ext := strings.ToLower(path.Ext(name))
	if ext == ".jcl" {
		return parseJCL(name, string(data))
	}
	return parseCOBOL(name, string(data), ext == ".cpy" || ext == ".copy")
}
func parseCOBOL(name, src string, copybook bool) []declaration {
	out := []declaration{}
	cur := -1
	if copybook {
		out = append(out, declaration{path: name, kind: "copybook", name: strings.TrimSuffix(path.Base(name), path.Ext(name)), line: 1})
		cur = 0
	}
	observations := 0
	for i, line := range strings.Split(src, "\n") {
		if observations >= maxFacts {
			break
		}
		line = strings.TrimSuffix(line, "\r")
		// Fixed-format sequence columns can contain change identifiers, not just digits.
		if len(line) >= 7 && (line[6] == '*' || line[6] == '/') && sequenceColumns(line[:6]) {
			continue
		}
		if len(line) >= 7 && fixedPrefix(line[:6]) && strings.ContainsRune(" Dd-", rune(line[6])) {
			indicator := line[6]
			if indicator == 'D' || indicator == 'd' {
				continue
			}
			if indicator == '-' {
				if cur >= 0 {
					refs := out[cur].refs
					if len(refs) > 0 && refs[len(refs)-1].line == i && refs[len(refs)-1].kind == "copy" {
						out[cur].refs[len(refs)-1].dynamic = true
					}
					out[cur].refs = append(out[cur].refs, reference{kind: "continuation", line: i + 1, dynamic: true})
				}
				continue
			}
			end := min(len(line), 72)
			line = line[7:end]
		}
		line = withoutCOBOLComment(line)
		tokens := cobolTokens(line)
		for j := 0; j < len(tokens); j++ {
			if observations >= maxFacts {
				break
			}
			keyword := strings.ToUpper(tokens[j])
			if keyword == "PROGRAM-ID" || keyword == "COPY" || keyword == "CALL" {
				observations++
			}
			if keyword == "PROGRAM-ID" {
				k := j + 1
				if k < len(tokens) && tokens[k] == "." {
					k++
				}
				if k < len(tokens) {
					n := unquote(tokens[k])
					if literalName.MatchString(n) {
						out = append(out, declaration{path: name, kind: "program", name: strings.ToUpper(n), line: i + 1})
						cur = len(out) - 1
					}
				}
				continue
			}
			if cur < 0 || (keyword != "COPY" && keyword != "CALL") {
				continue
			}
			if j+1 >= len(tokens) {
				out[cur].refs = append(out[cur].refs, reference{kind: strings.ToLower(keyword), line: i + 1, dynamic: true})
				continue
			}
			v := tokens[j+1]
			n := unquote(v)
			literal := literalName.MatchString(n)
			if keyword == "CALL" && !(strings.HasPrefix(v, "'") || strings.HasPrefix(v, "\"")) {
				literal = false
			}
			if keyword == "COPY" && (j+2 >= len(tokens) || tokens[j+2] != ".") {
				literal = false
			}
			out[cur].refs = append(out[cur].refs, reference{kind: strings.ToLower(keyword), name: strings.ToUpper(n), line: i + 1, dynamic: !literal})
		}
	}
	if observations >= maxFacts {
		out = append(out, declaration{path: name, kind: "limit", line: 1})
	}
	return out
}

// Stop at an unterminated quoted literal rather than interpreting its contents
// as source code. Doubled quotes belong to the enclosing literal.
func cobolTokens(s string) []string {
	var tokens []string
	for len(s) > 0 {
		loc := cobolToken.FindStringIndex(s)
		quote := strings.IndexAny(s, "\"'")
		if quote >= 0 && (loc == nil || quote <= loc[0]) {
			q := s[quote]
			end := quote + 1
			for end < len(s) {
				if s[end] == q {
					if end+1 < len(s) && s[end+1] == q {
						end += 2
						continue
					}
					break
				}
				end++
			}
			if end == len(s) {
				break
			}
			tokens = append(tokens, s[quote:end+1])
			s = s[end+1:]
			continue
		}
		if loc == nil {
			break
		}
		tokens = append(tokens, s[loc[0]:loc[1]])
		s = s[loc[1]:]
	}
	return tokens
}

func sequenceColumns(s string) bool {
	for _, c := range s {
		if c < ' ' || c > '~' {
			return false
		}
	}
	return true
}
func fixedPrefix(s string) bool {
	for _, r := range s {
		if r != ' ' && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}
func withoutCOBOLComment(s string) string {
	var quote rune
	for i, r := range s {
		if quote != 0 {
			if r == quote {
				quote = 0
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			continue
		}
		if r == '*' && i+1 < len(s) && s[i+1] == '>' {
			return s[:i]
		}
	}
	return s
}
func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') {
		return s[1 : len(s)-1]
	}
	return s
}

// jclOperands reads assignments outside quoted strings. Quoted values are
// returned intact so callers can conservatively qualify unsupported forms.
func jclOperands(s string) map[string]string {
	out := map[string]string{}
	depth := 0
	for i := 0; i < len(s); {
		if s[i] == '\'' || s[i] == '"' {
			q := s[i]
			i++
			for i < len(s) {
				if s[i] == q {
					i++
					if i < len(s) && s[i] == q {
						i++
						continue
					}
					break
				}
				i++
			}
			continue
		}
		if s[i] == '(' {
			depth++
			i++
			continue
		}
		if s[i] == ')' {
			if depth > 0 {
				depth--
			}
			i++
			continue
		}
		if depth > 0 {
			i++
			continue
		}
		if !(s[i] >= 'A' && s[i] <= 'Z' || s[i] >= 'a' && s[i] <= 'z') {
			i++
			continue
		}
		start := i
		for i < len(s) && (s[i] >= 'A' && s[i] <= 'Z' || s[i] >= 'a' && s[i] <= 'z' || s[i] >= '0' && s[i] <= '9') {
			i++
		}
		key := strings.ToUpper(s[start:i])
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) || s[i] != '=' {
			continue
		}
		i++
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		start = i
		if i < len(s) && (s[i] == '\'' || s[i] == '"') {
			q := s[i]
			i++
			for i < len(s) {
				if s[i] == q {
					i++
					if i < len(s) && s[i] == q {
						i++
						continue
					}
					break
				}
				i++
			}
		} else if i < len(s) && s[i] == '(' {
			out[key] = ""
			continue
		} else {
			for i < len(s) && s[i] != ',' && s[i] != ' ' && s[i] != '\t' {
				i++
			}
		}
		if _, exists := out[key]; !exists {
			out[key] = s[start:i]
		} else {
			out[key] = ""
		}
	}
	return out
}

func parseJCL(name, src string) []declaration {
	var out []declaration
	job, step := -1, -1
	inStream, delimiter := "", "/*"
	observations := 0
	for i, line := range strings.Split(src, "\n") {
		if observations >= maxFacts {
			break
		}
		observations++
		line = strings.TrimSuffix(line, "\r")
		if inStream != "" {
			if strings.TrimSpace(line) == delimiter {
				inStream = ""
				continue
			}
			if inStream == "star" && delimiter == "/*" && strings.HasPrefix(line, "//") {
				inStream = ""
			} else {
				continue
			}
		}
		if strings.TrimSpace(line) == "//" {
			job, step = -1, -1
			continue
		}
		if strings.HasPrefix(line, "//*") {
			continue
		}
		m := jclStatement.FindStringSubmatch(line)
		if m == nil {
			if strings.HasPrefix(line, "// ") && step >= 0 {
				refs := out[step].refs
				if len(refs) > 0 && refs[len(refs)-1].kind == "dd" {
					ops := jclOperands(line[3:])
					value := ops["DSN"]
					if value == "" {
						value = ops["DSNAME"]
					}
					if value != "" {
						r := &out[step].refs[len(refs)-1]
						r.name = strings.SplitN(r.name, ":", 2)[0] + ":" + strings.ToUpper(value)
						r.dynamic = !literalDataset(value)
						r.endLine = i + 1
						continue
					}
				}
				out[step].refs = append(out[step].refs, reference{kind: "continuation", line: i + 1, dynamic: true})
			}
			continue
		}
		id, kind, tail := strings.ToUpper(m[1]), strings.ToUpper(m[2]), m[3]
		switch kind {
		case "JOB":
			out = append(out, declaration{path: name, kind: "job", name: id, line: i + 1})
			job = len(out) - 1
			step = -1
		case "EXEC":
			if job < 0 {
				continue
			}
			out = append(out, declaration{path: name, kind: "step", name: id, line: i + 1, refs: []reference{{kind: "job", name: out[job].name, line: i + 1}}})
			step = len(out) - 1
			ops := jclOperands(tail)
			typ, value := "PGM", ops["PGM"]
			if value == "" {
				typ, value = "PROC", ops["PROC"]
			}
			if value == "" {
				positional := strings.TrimSpace(strings.SplitN(tail, ",", 2)[0])
				if literalName.MatchString(positional) {
					typ, value = "PROC", positional
				}
			}
			if value == "" {
				out[step].refs = append(out[step].refs, reference{kind: "proc", line: i + 1, dynamic: true})
				continue
			}
			value = strings.ToUpper(value)
			out[step].refs = append(out[step].refs, reference{kind: strings.ToLower(typ), name: value, line: i + 1, dynamic: !literalName.MatchString(value)})
		case "DD":
			first := strings.ToUpper(strings.TrimSpace(strings.SplitN(tail, ",", 2)[0]))
			if first == "*" || first == "DATA" {
				delimiter = "/*"
				if dlm, ok := jclOperands(tail)["DLM"]; ok {
					delimiter = "\x00" // Unsupported delimiters cannot safely end the data.
					if len(dlm) == 4 && dlm[0] == '\'' && dlm[3] == '\'' {
						delimiter = dlm[1:3]
					}
				}
				if first == "*" {
					inStream = "star"
				} else {
					inStream = "data"
				}
			}
			if step < 0 {
				continue
			}
			ref := reference{kind: "dd", name: id, line: i + 1}
			ops := jclOperands(tail)
			value := ops["DSN"]
			if value == "" {
				value = ops["DSNAME"]
			}
			if value != "" {
				ref.name = id + ":" + strings.ToUpper(value)
				ref.dynamic = !literalDataset(value)
			}
			out[step].refs = append(out[step].refs, ref)
		}
	}
	if observations >= maxFacts {
		out = append(out, declaration{path: name, kind: "limit", line: 1})
	}
	return out
}
