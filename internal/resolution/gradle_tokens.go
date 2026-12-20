package resolution

import "strings"

type gradleToken struct {
	value   string
	literal bool
	line    int
}

func gradleTokens(content []byte) ([]gradleToken, bool) {
	if len(content) > 1<<20 {
		return nil, false
	}
	out := []gradleToken{}
	line := 1
	for i := 0; i < len(content); {
		if len(out) >= 32768 {
			return nil, false
		}
		c := content[i]
		if c == '\n' {
			line++
			i++
			continue
		}
		if c == ' ' || c == '\r' || c == '\t' {
			i++
			continue
		}
		if c == '/' && i+1 < len(content) && content[i+1] == '/' {
			for i < len(content) && content[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(content) && content[i+1] == '*' {
			i += 2
			closed := false
			commentDepth := 1
			for i+1 < len(content) {
				if content[i] == '\n' {
					line++
				}
				if content[i] == '/' && content[i+1] == '*' {
					commentDepth++
					i += 2
					continue
				}
				if content[i] == '*' && content[i+1] == '/' {
					i += 2
					commentDepth--
					if commentDepth == 0 {
						closed = true
						break
					}
					continue
				}
				i++
			}
			if !closed {
				return nil, false
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote := c
			startLine := line
			i++
			start := i
			// Triple quoted strings and slashy Groovy strings are not in this subset.
			if i+1 < len(content) && content[i] == quote && content[i+1] == quote {
				return nil, false
			}
			escaped := false
			for i < len(content) && content[i] != quote {
				if content[i] == '\\' {
					escaped = true
					i++
					if i >= len(content) {
						return nil, false
					}
				}
				if content[i] == '\n' {
					return nil, false
				}
				i++
			}
			if i >= len(content) {
				return nil, false
			}
			value := string(content[start:i])
			i++
			if escaped || strings.Contains(value, "$") {
				out = append(out, gradleToken{value: "<dynamic>", line: startLine})
			} else {
				out = append(out, gradleToken{value: value, literal: true, line: startLine})
			}
			continue
		}
		if c == '/' {
			return nil, false
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || (c >= '0' && c <= '9') {
			start := i
			for i < len(content) {
				b := content[i]
				if !((b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_') {
					break
				}
				i++
			}
			out = append(out, gradleToken{value: string(content[start:i]), line: line})
			continue
		}
		out = append(out, gradleToken{value: string(c), line: line})
		i++
	}
	stack := []string{}
	for _, token := range out {
		if token.literal {
			continue
		}
		switch token.value {
		case "(", "[", "{":
			stack = append(stack, token.value)
		case ")", "]", "}":
			if len(stack) == 0 {
				return nil, false
			}
			open := stack[len(stack)-1]
			if (token.value == ")" && open != "(") || (token.value == "]" && open != "[") || (token.value == "}" && open != "{") {
				return nil, false
			}
			stack = stack[:len(stack)-1]
		}
	}
	return out, len(stack) == 0
}
