package registries

import (
	"strings"
	"unicode"
)

type gradleToken struct {
	kind byte
	text string
}

// A bare Groovy command can take a slashy string argument. For a return
// or throw expression, recognize a simple divisor ending the block and
// leave more ambiguous command syntax opaque.
func groovyDivisionAfterWord(before gradleToken, rest string) bool {
	if strings.ContainsRune("=(.+-*/%,[", rune(before.kind)) {
		return true
	}
	if before.kind != 'w' || (before.text != "return" && before.text != "throw") {
		return false
	}
	rest = strings.TrimLeft(rest, " \t")
	end := 0
	for end < len(rest) && (rest[end] == '_' || unicode.IsLetter(rune(rest[end])) || unicode.IsDigit(rune(rest[end]))) {
		end++
	}
	if end == 0 {
		return false
	}
	tail := strings.TrimLeft(rest[end:], " \t\r\n")
	tail = strings.TrimLeft(strings.TrimPrefix(tail, ";"), " \t\r\n")
	return tail == "" || tail[0] == '}'
}

// gradleTokens recognizes only enough syntax to delimit strings, comments and
// blocks. It never executes scripts or retains comments in observations.
func gradleTokens(src string, kotlin bool) ([]gradleToken, bool) {
	tokens := make([]gradleToken, 0, 128)
	for i := 0; i < len(src); {
		if len(tokens) >= MaxXMLTokens {
			return nil, false
		}
		ch := src[i]
		if ch == '\n' {
			tokens = append(tokens, gradleToken{kind: '\n'})
			i++
			continue
		}
		if ch == ' ' || ch == '\t' || ch == '\r' {
			i++
			continue
		}
		if ch == '/' && i+1 < len(src) && src[i+1] == '/' {
			i += 2
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if ch == '/' && i+1 < len(src) && src[i+1] == '*' {
			i += 2
			depth := 1
			newline := false
			for i < len(src) && depth > 0 {
				if src[i] == '\n' {
					newline = true
				}
				if kotlin && i+1 < len(src) && src[i:i+2] == "/*" {
					depth++
					i += 2
				} else if i+1 < len(src) && src[i:i+2] == "*/" {
					depth--
					i += 2
				} else {
					i++
				}
			}
			if depth != 0 {
				return nil, false
			}
			if newline {
				tokens = append(tokens, gradleToken{kind: '\n'})
			}
			continue
		}
		if ch == '$' && i+1 < len(src) && src[i+1] == '/' {
			return nil, false
		}
		if ch == '/' {
			// A slash after an expression is division; otherwise it may start
			// a Groovy slashy string, whose contents must remain opaque.
			prev := len(tokens) - 1
			division := kotlin
			if !kotlin && prev >= 0 {
				last := tokens[prev].kind
				if last == 'w' {
					if prev == 0 || !groovyDivisionAfterWord(tokens[prev-1], src[i+1:]) {
						return nil, false
					}
					division = true
				} else {
					division = last == 's' || last == 'd' || last == ')' || last == ']' || last >= '0' && last <= '9'
				}
			}
			if division {
				tokens = append(tokens, gradleToken{kind: '/'})
				i++
				continue
			}
			i++
			closed := false
			for i < len(src) {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == '/' {
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, false
			}
			tokens = append(tokens, gradleToken{kind: 'd'})
			continue
		}
		if (ch == '\'' || ch == '"') && i+2 < len(src) && src[i+1] == ch && src[i+2] == ch {
			return nil, false
		}
		if ch == '\'' || ch == '"' {
			quote := ch
			i++
			start := i
			dynamic := false
			for i < len(src) && src[i] != quote {
				if src[i] == '\\' {
					dynamic = true
					i++
					if i >= len(src) {
						return nil, false
					}
				}
				if src[i] == '$' {
					dynamic = true
				}
				i++
			}
			if i >= len(src) {
				return nil, false
			}
			value := src[start:i]
			i++
			if dynamic {
				tokens = append(tokens, gradleToken{kind: 'd'})
			} else {
				tokens = append(tokens, gradleToken{kind: 's', text: value})
			}
			continue
		}
		if unicode.IsLetter(rune(ch)) || ch == '_' {
			start := i
			i++
			for i < len(src) && (unicode.IsLetter(rune(src[i])) || unicode.IsDigit(rune(src[i])) || src[i] == '_' || src[i] == '-') {
				i++
			}
			tokens = append(tokens, gradleToken{kind: 'w', text: src[start:i]})
			continue
		}
		tokens = append(tokens, gradleToken{kind: ch})
		i++
	}
	return tokens, true
}

func parseGradle(c *Configuration, content []byte) {
	tokens, ok := gradleTokens(string(content), strings.HasSuffix(c.Path, ".kts"))
	if !ok {
		c.fail("unsupported_gradle_syntax", "unsupported")
		return
	}
	var stack []string
	mavenSeen := map[int]bool{}
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		if t.kind == '{' {
			name := ""
			previous := i - 1
			for previous >= 0 && tokens[previous].kind == '\n' {
				previous--
			}
			if previous >= 0 && tokens[previous].kind == 'w' {
				name = tokens[previous].text
			}
			stack = append(stack, name)
			if len(stack) > MaxXMLDepth {
				c.fail("gradle_depth_limit", "incomplete")
				return
			}
			continue
		}
		if t.kind == '}' {
			if len(stack) == 0 {
				c.fail("invalid_gradle_blocks", "invalid")
				return
			}
			if len(stack) >= 2 && stack[len(stack)-1] == "maven" && stack[len(stack)-2] == "repositories" {
				if !mavenSeen[len(stack)] {
					c.omit("unsupported_gradle_repository_url")
				}
				delete(mavenSeen, len(stack))
			}
			stack = stack[:len(stack)-1]
			continue
		}
		if t.kind == 'w' && len(stack) > 0 && stack[len(stack)-1] == "repositories" {
			next := gradleSkipNewlines(tokens, i+1)
			if t.text != "maven" || next >= len(tokens) || tokens[next].kind != '{' {
				c.omit("unsupported_gradle_repository_syntax")
			}
		}
		if t.kind == 'w' && t.text == "setUrl" && len(stack) >= 2 && stack[len(stack)-1] == "maven" && stack[len(stack)-2] == "repositories" {
			c.omit("unsupported_gradle_repository_url")
		}
		if t.kind != 'w' || t.text != "url" || len(stack) < 2 || stack[len(stack)-1] != "maven" || stack[len(stack)-2] != "repositories" {
			continue
		}
		mavenSeen[len(stack)] = true
		// Only a bare statement can assign the repository property. Local
		// declarations and references within another expression are not setters.
		previous := i - 1
		for previous >= 0 && tokens[previous].kind == '\n' {
			previous--
		}
		if previous >= 0 && tokens[previous].kind == 'w' && (tokens[previous].text == "def" || tokens[previous].text == "val" || tokens[previous].text == "var") ||
			i > 0 && tokens[i-1].kind != '\n' && tokens[i-1].kind != '{' && tokens[i-1].kind != ';' && tokens[i-1].kind != '}' {
			c.omit("unsupported_gradle_repository_url")
			continue
		}
		j := gradleSkipNewlines(tokens, i+1)
		if j < len(tokens) && tokens[j].kind == '=' {
			j = gradleSkipNewlines(tokens, j+1)
		} else if j != i+1 {
			// A bare `url` followed by a new statement is not a setter call.
			c.omit("unsupported_gradle_repository_url")
			continue
		}
		wrapped := false
		if j < len(tokens) && tokens[j].kind == 'w' && tokens[j].text == "uri" {
			j = gradleSkipNewlines(tokens, j+1)
			if j >= len(tokens) || tokens[j].kind != '(' {
				c.omit("unsupported_gradle_repository_url")
				continue
			}
			j = gradleSkipNewlines(tokens, j+1)
			wrapped = true
		}
		if j >= len(tokens) || (tokens[j].kind != 's' && tokens[j].kind != 'd') {
			c.omit("unsupported_gradle_repository_url")
			continue
		}
		value := tokens[j]
		j++
		if wrapped {
			j = gradleSkipNewlines(tokens, j)
			if j >= len(tokens) || tokens[j].kind != ')' {
				c.omit("unsupported_gradle_repository_url")
				continue
			}
			j++
		}
		// A newline may separate statements, but operators and casts can continue
		// an expression on the following line. Never retain a literal prefix.
		next := j
		for next < len(tokens) && tokens[next].kind == '\n' {
			next++
		}
		continued := next < len(tokens) && (strings.ContainsRune("+?.[?:*/%<>=!&|", rune(tokens[next].kind)) || tokens[next].kind == 'w' && (tokens[next].text == "as" || tokens[next].text == "in"))
		if j < len(tokens) && (tokens[j].kind != '\n' && tokens[j].kind != ';' && tokens[j].kind != '}' || tokens[j].kind == '\n' && continued) {
			c.omit("unsupported_gradle_repository_url")
			continue
		}
		e := &Endpoint{Status: "unresolved"}
		if value.kind == 's' {
			e = endpoint(value.text)
		}
		scope := "repositories"
		if len(stack) >= 3 && stack[len(stack)-3] != "" {
			switch stack[len(stack)-3] {
			case "buildscript", "pluginManagement", "dependencyResolutionManagement":
				scope = stack[len(stack)-3] + " repositories"
			default:
				c.omit("unsupported_gradle_repository_context")
			}
		}
		c.add(qualify(c, Declaration{Section: "gradleRepositories", Operation: "add", Semantics: "declared", Applicability: "unresolved", Scope: label(scope, "name"), Endpoint: e}))
	}
	if len(stack) != 0 {
		c.fail("invalid_gradle_blocks", "invalid")
	}
}

// gradleSkipNewlines handles whitespace only at grammar positions where a
// line break cannot terminate the declaration or the uri argument.
func gradleSkipNewlines(tokens []gradleToken, i int) int {
	for i < len(tokens) && tokens[i].kind == '\n' {
		i++
	}
	return i
}
