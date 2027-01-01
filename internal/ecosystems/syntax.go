package ecosystems

import (
	"regexp"
	"strings"
)

// Syntax names the comments and strings of a manifest language. It is enough to
// tell code from text, not to parse or evaluate the language.
type Syntax struct {
	// Line openers start a comment that ends with the line.
	Line []string
	// Spans are tried in order, so a longer opener comes before its prefix.
	Spans []Span
	// Heredoc recognizes <<ID, <<-ID and <<~ID.
	Heredoc bool
	// Pod recognizes Perl documentation, from a line that starts with a
	// =directive to =cut.
	Pod bool
}

// Span is a block comment or a string.
type Span struct {
	Open, Close string
	Comment     bool
	// Nested comments end with the matching closer.
	Nested bool
	// Multiline strings can contain line breaks.
	Multiline bool
	// Escape means that a backslash protects the next character.
	Escape bool
	// LineStart markers only count at the start of a line.
	LineStart bool
	// Skip lists longer sequences that contain Close but do not end the span.
	Skip []string
}

func quote(mark string) Span { return Span{Open: mark, Close: mark, Escape: true} }
func longQuote(mark string) Span {
	return Span{Open: mark, Close: mark, Escape: true, Multiline: true}
}
func comment(open, end string) Span { return Span{Open: open, Close: end, Comment: true} }
func nestedComment(open, end string) Span {
	return Span{Open: open, Close: end, Comment: true, Nested: true}
}
func raw(open, end string) Span { return Span{Open: open, Close: end, Multiline: true} }

// Syntaxes of the manifest languages. Plain text formats only have comments.
var (
	hashText  = &Syntax{Line: []string{"#"}}
	slashText = &Syntax{Line: []string{"//", "#"}}
	Python    = &Syntax{Line: []string{"#"}, Spans: []Span{longQuote(`"""`), longQuote("'''"), quote(`"`), quote("'")}}
	Ruby      = &Syntax{Line: []string{"#"}, Spans: []Span{{Open: "=begin", Close: "=end", Comment: true, LineStart: true}, longQuote(`"`), longQuote("'")}, Heredoc: true}
	perl      = &Syntax{Line: []string{"#"}, Spans: []Span{longQuote(`"`), longQuote("'")}, Heredoc: true, Pod: true}
	Elixir    = &Syntax{Line: []string{"#"}, Spans: []Span{longQuote(`"""`), longQuote("'''"), longQuote(`"`), longQuote("'")}}
	erlang    = &Syntax{Line: []string{"%"}, Spans: []Span{longQuote(`"`), longQuote("'")}}
	HCL       = &Syntax{Line: []string{"#", "//"}, Spans: []Span{comment("/*", "*/"), quote(`"`)}, Heredoc: true}
	Swift     = &Syntax{Line: []string{"//"}, Spans: []Span{nestedComment("/*", "*/"), longQuote(`"""`), quote(`"`)}}
	nix       = &Syntax{Line: []string{"#"}, Spans: []Span{comment("/*", "*/"), {Open: "''", Close: "''", Multiline: true, Skip: []string{"'''", "''$", "''\\"}}, longQuote(`"`)}}
	opam      = &Syntax{Line: []string{"#"}, Spans: []Span{nestedComment("(*", "*)"), longQuote(`"""`), longQuote(`"`)}}
	prolog    = &Syntax{Line: []string{"%"}, Spans: []Span{comment("/*", "*/"), quote(`"`), quote("'")}}
	haskell   = &Syntax{Line: []string{"--"}, Spans: []Span{nestedComment("{-", "-}")}}
	lean      = &Syntax{Line: []string{"--"}, Spans: []Span{nestedComment("/-", "-/"), quote(`"`)}}
	nim       = &Syntax{Line: []string{"#"}, Spans: []Span{nestedComment("#[", "]#"), raw(`"""`, `"""`), quote(`"`)}}
	dlang     = &Syntax{Line: []string{"//", "#", "--"}, Spans: []Span{comment("/*", "*/"), raw("`", "`"), quote(`"`)}}
	clojure   = &Syntax{Line: []string{";"}, Spans: []Span{longQuote(`"`)}}
	zig       = &Syntax{Line: []string{"//"}, Spans: []Span{quote(`"`)}}
	xml       = &Syntax{Spans: []Span{comment("<!--", "-->"), raw("<![CDATA[", "]]>")}}
	luaSpans  = []Span{comment("--[[", "]]"), comment("--[=[", "]=]"), comment("--[==[", "]==]"), raw("[[", "]]"), raw("[=[", "]=]"), raw("[==[", "]==]"), quote(`"`), quote("'")}
	lua       = &Syntax{Line: []string{"--"}, Spans: luaSpans}
)

// Code is source text with its comments and multi-line strings blanked. Offsets
// match the original text.
type Code struct {
	text    []byte
	literal []bool // Positions inside a string.
	// Whole is false when a span never ends. The text after its opener is blank
	// because it could belong to either side.
	Whole bool
}

var heredoc = regexp.MustCompile("^<<[~-]?(?:([A-Za-z_][A-Za-z0-9_]*)|\"([^\"\\n]+)\"|'([^'\\n]+)'|`([^`\\n]+)`)")

// Scan reads the text once. Its cost does not depend on how often an opener
// occurs.
func (s *Syntax) Scan(data []byte) Code {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	c := Code{text: []byte(text), literal: make([]bool, len(text)), Whole: true}
	var starts [256]bool
	starts['\n'] = true
	for _, l := range s.Line {
		starts[l[0]] = true
	}
	for _, p := range s.Spans {
		starts[p.Open[0]] = true
	}
	starts['<'] = starts['<'] || s.Heredoc
	starts['='] = starts['='] || s.Pod
	blank := func(from, to int) {
		for i := from; i < to; i++ {
			if c.text[i] != '\n' {
				c.text[i] = ' '
			}
		}
	}
	stop := func(at int) Code {
		blank(at, len(text))
		c.Whole = false
		return c
	}
	var pending []string // Heredocs whose bodies start on the next line.
next:
	for i := 0; i < len(text); {
		if !starts[text[i]] {
			i++
			continue
		}
		if text[i] == '\n' {
			i++
			for len(pending) > 0 {
				if i >= len(text) {
					return stop(i)
				}
				end := i + lineLength(text[i:])
				if strings.TrimSpace(text[i:end]) == pending[0] {
					pending = pending[1:]
				}
				blank(i, end)
				i = min(end+1, len(text))
			}
			continue
		}
		lineStart := i == 0 || text[i-1] == '\n'
		if s.Pod && lineStart && text[i] == '=' && i+1 < len(text) && isLetter(text[i+1]) {
			end := strings.Index(text[i:], "\n=cut")
			if end < 0 {
				blank(i, len(text))
				return c // Perl accepts documentation up to the end of the file.
			}
			end += i + len("\n=cut")
			blank(i, end)
			i = end
			continue
		}
		for _, p := range s.Spans {
			if !strings.HasPrefix(text[i:], p.Open) || p.LineStart && !lineStart {
				continue
			}
			end, closed := p.end(text, i)
			if !closed {
				return stop(i)
			}
			switch {
			case p.Comment:
				blank(i, end)
			case strings.Contains(text[i:end], "\n"):
				blank(i, end)
			default:
				for j := i; j < end; j++ {
					c.literal[j] = true
				}
			}
			i = end
			continue next
		}
		for _, l := range s.Line {
			if strings.HasPrefix(text[i:], l) {
				end := i + lineLength(text[i:])
				blank(i, end)
				i = end
				continue next
			}
		}
		if s.Heredoc {
			if m := heredoc.FindStringSubmatch(text[i:min(len(text), i+128)]); m != nil {
				pending = append(pending, m[1]+m[2]+m[3]+m[4])
				i += len(m[0])
				continue
			}
		}
		i++
	}
	if len(pending) > 0 {
		c.Whole = false
	}
	return c
}

func lineLength(text string) int {
	if n := strings.IndexByte(text, '\n'); n >= 0 {
		return n
	}
	return len(text)
}

func isLetter(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }

// end returns the offset after the span that starts at from. An ordinary string
// has to close on its own line.
func (p *Span) end(text string, from int) (int, bool) {
	depth := 1
scan:
	for i := from + len(p.Open); i < len(text); {
		for _, skip := range p.Skip {
			if strings.HasPrefix(text[i:], skip) {
				i += len(skip)
				continue scan
			}
		}
		switch {
		case p.Escape && text[i] == '\\':
			i += 2
			if i <= len(text) && text[i-1] == '\n' && !p.Multiline {
				return 0, false
			}
			continue
		case text[i] == '\n' && !p.Comment && !p.Multiline:
			return 0, false
		case strings.HasPrefix(text[i:], p.Close) && (!p.LineStart || text[i-1] == '\n'):
			i += len(p.Close)
			if depth--; depth == 0 {
				return i, true
			}
			continue
		case p.Nested && strings.HasPrefix(text[i:], p.Open):
			depth++
			i += len(p.Open)
			continue
		}
		i++
	}
	return 0, false
}

// Find reports whether the pattern matches code. The first character of the
// match has to lie outside every comment and string. accept can reject a match.
func (c Code) Find(pattern *regexp.Regexp, accept func([]byte) bool) bool {
	ok := func(at []int) bool {
		first := at[0]
		for first < at[1] && strings.IndexByte(" \t\n\r", c.text[first]) >= 0 {
			first++
		}
		return first < at[1] && !c.literal[first] && (accept == nil || accept(c.text[first:at[1]]))
	}
	// The first match nearly always decides.
	at := pattern.FindIndex(c.text)
	if at == nil || ok(at) {
		return at != nil
	}
	for _, at := range pattern.FindAllIndex(c.text, -1) {
		if ok(at) {
			return true
		}
	}
	return false
}
