package mainframe

import (
	"path"
	"regexp"
	"strings"
)

var cobolToken = regexp.MustCompile(`['"]|[A-Za-z][A-Za-z0-9_-]*|[.]`)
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
	var layout cobolLayout
	observations := 0
	lineNo := 0
	for line := range strings.Lines(strings.TrimPrefix(src, "\uFEFF")) {
		if observations >= maxFacts {
			break
		}
		lineNo++
		line, continuation := layout.source(strings.TrimRight(line, "\r\n"))
		if continuation {
			if cur >= 0 {
				refs := out[cur].refs
				if len(refs) > 0 && refs[len(refs)-1].line == lineNo-1 && refs[len(refs)-1].kind == "copy" {
					refs[len(refs)-1].dynamic = true
				}
				out[cur].refs = append(refs, reference{kind: "continuation", line: lineNo, dynamic: true})
				observations++
			}
			continue
		}
		if line == "" {
			continue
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
						out = append(out, declaration{path: name, kind: "program", name: strings.ToUpper(n), line: lineNo})
						cur = len(out) - 1
					}
				}
				continue
			}
			if cur < 0 || (keyword != "COPY" && keyword != "CALL") {
				continue
			}
			if j+1 >= len(tokens) {
				out[cur].refs = append(out[cur].refs, reference{kind: strings.ToLower(keyword), line: lineNo, dynamic: true})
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
			out[cur].refs = append(out[cur].refs, reference{kind: strings.ToLower(keyword), name: strings.ToUpper(n), line: lineNo, dynamic: !literal})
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
		if loc == nil {
			break
		}
		quote := loc[0]
		if q := s[quote]; q == '\'' || q == '"' {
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
		tokens = append(tokens, s[loc[0]:loc[1]])
		s = s[loc[1]:]
	}
	return tokens
}

type cobolLayout uint8

const (
	layoutUnknown cobolLayout = iota
	layoutFixed
	layoutFree
)

var cobolHeader = regexp.MustCompile(`(?i)^(?:(?:IDENTIFICATION|ID)\s+DIVISION|PROGRAM-ID)\s*\.`)
var sourceFormat = regexp.MustCompile(`(?i)^>>\s*SOURCE\s+(?:FORMAT\s+)?(?:IS\s+)?(FREE|FIXED)\.?\s*(?:\*>.*)?$`)

// A directive applies to subsequent lines. Without one, infer the layout
// from the first structural header, never from operators in a statement.
func (layout *cobolLayout) source(line string) (code string, continuation bool) {
	trimmed := strings.TrimLeft(line, " \t")
	if strings.HasPrefix(trimmed, "*>") || strings.HasPrefix(trimmed, "* ") {
		return "", false
	}
	fixed := *layout != layoutFree && len(line) >= 7 && sequenceColumns(line[:6])
	if *layout == layoutUnknown {
		switch {
		case fixed && line[6] == ' ' && cobolHeader.MatchString(strings.TrimLeft(line[7:], " \t")):
			*layout = layoutFixed
		case cobolHeader.MatchString(trimmed):
			*layout = layoutFree
			fixed = false
		case fixed:
			// Headerless copybooks may have a blank sequence field or
			// compact change tags. A free expression can span those columns.
			tag := strings.Trim(line[:6], " ")
			fixed = tag == "" || (!strings.Contains(tag, " ") && strings.ContainsAny(tag, "0123456789"))
		}
	}
	if fixed {
		switch line[6] {
		case '*', '/', 'D', 'd':
			return "", false
		case '-':
			return "", true
		case ' ':
			line = line[7:min(len(line), 72)]
			trimmed = strings.TrimLeft(line, " \t")
		}
	}
	if strings.HasPrefix(trimmed, ">>") {
		if m := sourceFormat.FindStringSubmatch(trimmed); m != nil {
			*layout = layoutFixed
			if strings.EqualFold(m[1], "FREE") {
				*layout = layoutFree
			}
		}
		return "", false
	}
	return line, false
}

func sequenceColumns(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] > '~' {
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

// EXEC's first operand selects the target. Subsequent parameters and
// trailing comments may themselves contain PGM= or PROC= text.
func execTarget(tail string, line int) reference {
	r := reference{kind: "proc", line: line, dynamic: true}
	operand, _, _ := strings.Cut(strings.TrimSpace(tail), ",")
	if i := strings.IndexAny(operand, "= \t"); i >= 0 {
		key := operand[:i]
		rest := strings.TrimLeft(operand[i:], " \t")
		if value, assigned := strings.CutPrefix(rest, "="); assigned {
			switch strings.ToUpper(key) {
			case "PGM":
				r.kind = "pgm"
			case "PROC":
			default:
				return r
			}
			operand = strings.TrimLeft(value, " \t")
			if end := strings.IndexAny(operand, " \t"); end >= 0 {
				operand = operand[:end]
			}
		} else {
			operand = key
		}
	}
	if literalName.MatchString(operand) {
		r.name = strings.ToUpper(operand)
		r.dynamic = false
	}
	return r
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
			out[step].refs = append(out[step].refs, execTarget(tail, i+1))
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
