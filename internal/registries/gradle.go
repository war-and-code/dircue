package registries

import (
	"strings"

	"github.com/war-and-code/dircue/v2/internal/gradlelexer"
)

type gradleToken = gradlelexer.Token

func gradleTokens(src string, kotlin bool) ([]gradleToken, bool) {
	tokens, ok := gradlelexer.Lex(src, kotlin)
	for i := range tokens {
		if tokens[i].Kind == 'r' {
			tokens[i].Kind = 'd'
		}
	}
	return tokens, ok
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
		if t.Kind == '{' {
			name := ""
			previous := i - 1
			for previous >= 0 && tokens[previous].Kind == '\n' {
				previous--
			}
			if previous >= 0 && tokens[previous].Kind == 'w' {
				name = tokens[previous].Text
			}
			stack = append(stack, name)
			if len(stack) > MaxXMLDepth {
				c.fail("gradle_depth_limit", "incomplete")
				return
			}
			continue
		}
		if t.Kind == '}' {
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
		if t.Kind == 'w' && len(stack) > 0 && stack[len(stack)-1] == "repositories" {
			next := gradleSkipNewlines(tokens, i+1)
			if t.Text != "maven" || next >= len(tokens) || tokens[next].Kind != '{' {
				c.omit("unsupported_gradle_repository_syntax")
			}
		}
		if t.Kind == 'w' && t.Text == "setUrl" && len(stack) >= 2 && stack[len(stack)-1] == "maven" && stack[len(stack)-2] == "repositories" {
			c.omit("unsupported_gradle_repository_url")
		}
		if t.Kind != 'w' || t.Text != "url" || len(stack) < 2 || stack[len(stack)-1] != "maven" || stack[len(stack)-2] != "repositories" {
			continue
		}
		mavenSeen[len(stack)] = true
		// Only a bare statement can assign the repository property. Local
		// declarations and references within another expression are not setters.
		previous := i - 1
		for previous >= 0 && tokens[previous].Kind == '\n' {
			previous--
		}
		if previous >= 0 && tokens[previous].Kind == 'w' && (tokens[previous].Text == "def" || tokens[previous].Text == "val" || tokens[previous].Text == "var") ||
			i > 0 && tokens[i-1].Kind != '\n' && tokens[i-1].Kind != '{' && tokens[i-1].Kind != ';' && tokens[i-1].Kind != '}' {
			c.omit("unsupported_gradle_repository_url")
			continue
		}
		j := gradleSkipNewlines(tokens, i+1)
		if j < len(tokens) && tokens[j].Kind == '=' {
			j = gradleSkipNewlines(tokens, j+1)
		} else if j != i+1 {
			// A bare `url` followed by a new statement is not a setter call.
			c.omit("unsupported_gradle_repository_url")
			continue
		}
		wrapped := false
		if j < len(tokens) && tokens[j].Kind == 'w' && tokens[j].Text == "uri" {
			j = gradleSkipNewlines(tokens, j+1)
			if j >= len(tokens) || tokens[j].Kind != '(' {
				c.omit("unsupported_gradle_repository_url")
				continue
			}
			j = gradleSkipNewlines(tokens, j+1)
			wrapped = true
		}
		if j >= len(tokens) || (tokens[j].Kind != 's' && tokens[j].Kind != 'd') {
			c.omit("unsupported_gradle_repository_url")
			continue
		}
		value := tokens[j]
		j++
		if wrapped {
			j = gradleSkipNewlines(tokens, j)
			if j >= len(tokens) || tokens[j].Kind != ')' {
				c.omit("unsupported_gradle_repository_url")
				continue
			}
			j++
		}
		// A newline may separate statements, but operators and casts can continue
		// an expression on the following line. Never retain a literal prefix.
		next := j
		for next < len(tokens) && tokens[next].Kind == '\n' {
			next++
		}
		continued := next < len(tokens) && (strings.ContainsRune("+?.[?:*/%<>=!&|", rune(tokens[next].Kind)) || tokens[next].Kind == 'w' && (tokens[next].Text == "as" || tokens[next].Text == "in"))
		if j < len(tokens) && (tokens[j].Kind != '\n' && tokens[j].Kind != ';' && tokens[j].Kind != '}' || tokens[j].Kind == '\n' && continued) {
			c.omit("unsupported_gradle_repository_url")
			continue
		}
		e := &Endpoint{Status: "unresolved"}
		if value.Kind == 's' {
			e = endpoint(value.Text)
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
	for i < len(tokens) && tokens[i].Kind == '\n' {
		i++
	}
	return i
}
