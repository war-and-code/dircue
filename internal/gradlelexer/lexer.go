package gradlelexer

import (
	"strings"
	"unicode"
)

type Token struct {
	Kind byte
	Text string
	Line int
}

// A bare Groovy command can take a slashy string argument. For a return
// or throw expression, recognize a simple divisor ending the block and
// leave more ambiguous command syntax opaque.
func groovyDivisionAfterWord(before Token, rest string) bool {
	if strings.ContainsRune("=(.+-*/%,[", rune(before.Kind)) {
		return true
	}
	if before.Kind != 'w' || (before.Text != "return" && before.Text != "throw") {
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

// Lex recognizes only enough syntax to delimit strings, comments and
// blocks. It never executes scripts or retains comments in observations.
func Lex(src string, kotlin bool) ([]Token, bool) {
	tokens := make([]Token, 0, 128)
	line, last := 1, 0
	for i := 0; i < len(src); {
		line += strings.Count(src[last:i], "\n")
		last = i
		if len(tokens) >= 32768 {
			return nil, false
		}
		ch := src[i]
		if ch == '\n' {
			tokens = append(tokens, Token{Line: line, Kind: '\n'})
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
				tokens = append(tokens, Token{Line: line, Kind: '\n'})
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
				last := tokens[prev].Kind
				if last == 'w' {
					if prev == 0 || !groovyDivisionAfterWord(tokens[prev-1], src[i+1:]) {
						return nil, false
					}
					division = true
				} else {
					division = last == 'n' || last == 's' || last == 'd' || last == ')' || last == ']'
				}
			}
			if division {
				tokens = append(tokens, Token{Line: line, Kind: '/'})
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
			tokens = append(tokens, Token{Line: line, Kind: 'r'})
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
				if src[i] == '\n' || src[i] == '\r' {
					return nil, false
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
				tokens = append(tokens, Token{Line: line, Kind: 'd'})
			} else {
				tokens = append(tokens, Token{Line: line, Kind: 's', Text: value})
			}
			continue
		}
		if ch >= '0' && ch <= '9' {
			start := i
			for i < len(src) && src[i] >= '0' && src[i] <= '9' {
				i++
			}
			tokens = append(tokens, Token{Line: line, Kind: 'n', Text: src[start:i]})
			continue
		}
		if unicode.IsLetter(rune(ch)) || ch == '_' {
			start := i
			i++
			for i < len(src) && (unicode.IsLetter(rune(src[i])) || unicode.IsDigit(rune(src[i])) || src[i] == '_' || src[i] == '-') {
				i++
			}
			tokens = append(tokens, Token{Line: line, Kind: 'w', Text: src[start:i]})
			continue
		}
		tokens = append(tokens, Token{Line: line, Kind: ch})
		i++
	}
	return tokens, true
}
