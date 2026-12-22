package mainframe

import (
	"path"
	"regexp"
	"strings"
)

var cobolToken = regexp.MustCompile(`'[^'\r\n]*'|"[^"\r\n]*"|[A-Za-z][A-Za-z0-9_-]*|[.]`)
var jclStatement = regexp.MustCompile(`(?i)^//([A-Za-z0-9@$#_-]+)\s+(JOB|EXEC|DD)\b(.*)$`)
var jclOperand = regexp.MustCompile(`(?i)\b(PGM|PROC|DSN|DSNAME)\s*=\s*([^,\s]+)`)
var literalName = regexp.MustCompile(`^[A-Za-z0-9@$#_-]{1,128}$`)
var datasetName = regexp.MustCompile(`^[A-Za-z0-9@$#_.-]{1,256}$`)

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
		if len(line) >= 7 && fixedPrefix(line[:6]) {
			indicator := line[6]
			if indicator == '*' || indicator == '/' || indicator == 'D' || indicator == 'd' {
				continue
			}
			if indicator == '-' {
				if cur >= 0 {
					out[cur].refs = append(out[cur].refs, reference{kind: "continuation", line: i + 1, dynamic: true})
				}
				continue
			}
			end := min(len(line), 72)
			line = line[7:end]
		}
		line = withoutCOBOLComment(line)
		tokens := cobolToken.FindAllString(line, -1)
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
			if keyword == "COPY" && j+2 < len(tokens) {
				switch strings.ToUpper(tokens[j+2]) {
				case "OF", "IN", "REPLACING":
					literal = false
				}
			}
			out[cur].refs = append(out[cur].refs, reference{kind: strings.ToLower(keyword), name: strings.ToUpper(n), line: i + 1, dynamic: !literal})
		}
	}
	if observations >= maxFacts {
		out = append(out, declaration{path: name, kind: "limit", line: 1})
	}
	return out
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
func parseJCL(name, src string) []declaration {
	var out []declaration
	job, step := -1, -1
	inStream := ""
	observations := 0
	for i, line := range strings.Split(src, "\n") {
		if observations >= maxFacts {
			break
		}
		observations++
		line = strings.TrimSuffix(line, "\r")
		if inStream != "" {
			if strings.HasPrefix(line, "/*") {
				inStream = ""
				continue
			}
			if inStream == "star" && strings.HasPrefix(line, "//") {
				inStream = ""
			} else {
				continue
			}
		}
		if strings.HasPrefix(line, "//*") {
			continue
		}
		m := jclStatement.FindStringSubmatch(line)
		if m == nil {
			if strings.HasPrefix(line, "// ") && step >= 0 {
				refs := out[step].refs
				if len(refs) > 0 && refs[len(refs)-1].kind == "dd" {
					op := jclOperand.FindStringSubmatch(line)
					if op != nil && (strings.EqualFold(op[1], "DSN") || strings.EqualFold(op[1], "DSNAME")) {
						r := &out[step].refs[len(refs)-1]
						r.name = strings.SplitN(r.name, ":", 2)[0] + ":" + strings.ToUpper(op[2])
						r.dynamic = !datasetName.MatchString(op[2])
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
			op := jclOperand.FindStringSubmatch(tail)
			if op == nil {
				out[step].refs = append(out[step].refs, reference{kind: "proc", line: i + 1, dynamic: true})
				continue
			}
			typ, value := strings.ToUpper(op[1]), strings.ToUpper(op[2])
			if typ != "PGM" && typ != "PROC" {
				continue
			}
			out[step].refs = append(out[step].refs, reference{kind: strings.ToLower(typ), name: value, line: i + 1, dynamic: !literalName.MatchString(value) || typ == "PROC"})
		case "DD":
			fields := strings.Fields(tail)
			if len(fields) > 0 && (fields[0] == "*" || strings.EqualFold(fields[0], "DATA")) {
				if fields[0] == "*" {
					inStream = "star"
				} else {
					inStream = "data"
				}
			}
			if step < 0 {
				continue
			}
			ref := reference{kind: "dd", name: id, line: i + 1}
			if op := jclOperand.FindStringSubmatch(tail); op != nil && (strings.EqualFold(op[1], "DSN") || strings.EqualFold(op[1], "DSNAME")) {
				ref.name = id + ":" + strings.ToUpper(op[2])
				ref.dynamic = !datasetName.MatchString(op[2])
			}
			out[step].refs = append(out[step].refs, ref)
		}
	}
	if observations >= maxFacts {
		out = append(out, declaration{path: name, kind: "limit", line: 1})
	}
	return out
}
