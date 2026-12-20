package registries

import (
	"strings"
	"unicode"
)

type gradleToken struct {
	kind byte
	text string
}

// gradleTokens recognizes only enough syntax to delimit strings, comments and
// blocks. It never executes scripts or retains comments in observations.
func gradleTokens(src string) ([]gradleToken, bool) {
	tokens := make([]gradleToken, 0, 128)
	for i := 0; i < len(src); {
		if len(tokens) >= MaxXMLTokens {
			return nil, false
		}
		ch := src[i]
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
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
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				return nil, false
			}
			i += end + 4
			continue
		}
		if ch == '/' {
			return nil, false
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
	tokens, ok := gradleTokens(string(content))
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
			if i > 0 && tokens[i-1].kind == 'w' {
				name = tokens[i-1].text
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
			if t.text != "maven" || i+1 >= len(tokens) || tokens[i+1].kind != '{' {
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
		j := i + 1
		if j < len(tokens) && tokens[j].kind == '=' {
			j++
		}
		wrapped := false
		if j < len(tokens) && tokens[j].kind == 'w' && tokens[j].text == "uri" {
			j++
			if j >= len(tokens) || tokens[j].kind != '(' {
				c.omit("unsupported_gradle_repository_url")
				continue
			}
			j++
			wrapped = true
		}
		if j >= len(tokens) || (tokens[j].kind != 's' && tokens[j].kind != 'd') {
			c.omit("unsupported_gradle_repository_url")
			continue
		}
		value := tokens[j]
		j++
		if wrapped {
			if j >= len(tokens) || tokens[j].kind != ')' {
				c.omit("unsupported_gradle_repository_url")
				continue
			}
			j++
		}
		// Reject concatenation and method calls, rather than reporting a prefix as a complete literal.
		if j < len(tokens) && (tokens[j].kind == '+' || tokens[j].kind == '.' || tokens[j].kind == '(') {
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
