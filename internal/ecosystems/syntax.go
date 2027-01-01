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
	// Heredoc recognizes <<ID, <<-ID and <<~ID. StrictHeredoc means that the
	// closing word of a plain <<ID has to start its line.
	Heredoc, StrictHeredoc bool
	// Delimited matches the operator and the opening delimiter of a string with
	// a free choice of delimiters, such as %q{text} in Ruby.
	Delimited *regexp.Regexp
	// Slash recognizes /regular expressions/ on one line.
	Slash bool
	// LongBrackets recognizes the [==[ text ]==] of Lua at every level.
	LongBrackets bool
	// End is a line after which the rest of the file is data.
	End *regexp.Regexp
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
	Ruby      = &Syntax{Line: []string{"#"}, Spans: []Span{{Open: "=begin", Close: "=end", Comment: true, LineStart: true}, longQuote(`"`), longQuote("'")}, Heredoc: true, StrictHeredoc: true,
		Delimited: regexp.MustCompile(`^%(?:[qQwWiIrsx][^A-Za-z0-9\s]|[(\[{<|!/])`), Slash: true, End: regexp.MustCompile(`(?m)^__END__$`)}
	perl = &Syntax{Line: []string{"#"}, Spans: []Span{longQuote(`"`), longQuote("'")}, Heredoc: true, StrictHeredoc: true, Pod: true,
		Delimited: regexp.MustCompile(`^(?:q[qwr]?|m|s|tr|y)(?:\s*[({\[<]|[/|!#~^"'])`), Slash: true, End: regexp.MustCompile(`(?m)^__(?:END|DATA)__$`)}
	Elixir  = &Syntax{Line: []string{"#"}, Spans: []Span{longQuote(`"""`), longQuote("'''"), longQuote(`"`), longQuote("'")}, Delimited: regexp.MustCompile(`^~[A-Za-z]+[(\[{</|"']`)}
	erlang  = &Syntax{Line: []string{"%"}, Spans: []Span{longQuote(`"`), longQuote("'")}}
	HCL     = &Syntax{Line: []string{"#", "//"}, Spans: []Span{comment("/*", "*/"), quote(`"`)}, Heredoc: true}
	Swift   = &Syntax{Line: []string{"//"}, Spans: []Span{nestedComment("/*", "*/"), raw(`#"""`, `"""#`), {Open: `#"`, Close: `"#`}, longQuote(`"""`), quote(`"`)}}
	nix     = &Syntax{Line: []string{"#"}, Spans: []Span{comment("/*", "*/"), {Open: "''", Close: "''", Multiline: true, Skip: []string{"'''", "''$", "''\\"}}, longQuote(`"`)}}
	opam    = &Syntax{Line: []string{"#"}, Spans: []Span{nestedComment("(*", "*)"), longQuote(`"""`), longQuote(`"`)}}
	prolog  = &Syntax{Line: []string{"%"}, Spans: []Span{comment("/*", "*/"), quote(`"`), quote("'")}}
	haskell = &Syntax{Line: []string{"--"}, Spans: []Span{nestedComment("{-", "-}")}}
	lean    = &Syntax{Line: []string{"--"}, Spans: []Span{nestedComment("/-", "-/"), quote(`"`)}}
	nim     = &Syntax{Line: []string{"#"}, Spans: []Span{nestedComment("#[", "]#"), raw(`"""`, `"""`), quote(`"`)}}
	dlang   = &Syntax{Line: []string{"//", "#", "--"}, Spans: []Span{comment("/*", "*/"), raw("`", "`"), quote(`"`)}}
	clojure = &Syntax{Line: []string{";"}, Spans: []Span{longQuote(`"`)}}
	zig     = &Syntax{Line: []string{"//"}, Spans: []Span{quote(`"`)}}
	xml     = &Syntax{Spans: []Span{comment("<!--", "-->"), raw("<![CDATA[", "]]>")}}
	lua     = &Syntax{Line: []string{"--"}, Spans: []Span{quote(`"`), quote("'")}, LongBrackets: true}
)

// Code is source text with its comments and multi-line strings blanked. Offsets
// match the original text.
type Code struct {
	text    []byte
	literal []bool // Positions inside a string.
	// Whole is false when a span never ends. The text after its opener is blank
	// because it could belong to either side.
	Whole bool
	// quoted means that the file has at least one string.
	quoted bool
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
	starts['/'] = starts['/'] || s.Slash
	starts['['] = starts['['] || s.LongBrackets
	if s.Delimited != nil {
		for _, c := range "%~qmsty" {
			starts[c] = true
		}
	}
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
	// literal marks a string. One that spans lines is blank, so that no pattern
	// matches at the start of its lines.
	literal := func(from, to int) {
		c.quoted = true
		if strings.Contains(text[from:to], "\n") {
			blank(from, to)
			return
		}
		for j := from; j < to; j++ {
			c.literal[j] = true
		}
	}
	dataFrom := len(text)
	if s.End != nil {
		if at := s.End.FindStringIndex(text); at != nil {
			dataFrom = at[0]
		}
	}
	// Heredocs whose bodies start on the next line.
	type openHeredoc struct {
		word   string
		strict bool
	}
	var pending []openHeredoc
next:
	for i := 0; i < len(text); {
		if !starts[text[i]] {
			i++
			continue
		}
		if i >= dataFrom {
			// A line inside a string could look like the end, so the rest is
			// as unreliable as an unfinished string.
			return stop(dataFrom)
		}
		if text[i] == '\n' {
			i++
			for len(pending) > 0 {
				if i >= len(text) {
					return stop(i)
				}
				end := i + lineLength(text[i:])
				if line := text[i:end]; line == pending[0].word || !pending[0].strict && strings.TrimSpace(line) == pending[0].word {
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
			if p.Comment {
				blank(i, end)
			} else {
				literal(i, end)
			}
			i = end
			continue next
		}
		if s.LongBrackets {
			note := strings.HasPrefix(text[i:], "--")
			start := i
			if note {
				start += 2
			}
			if end, found := longBracket(text, start); found {
				if end < 0 {
					return stop(i)
				}
				if note {
					blank(i, end)
				} else {
					literal(i, end)
				}
				i = end
				continue
			}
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
				indented := m[0][2] == '-' || m[0][2] == '~'
				pending = append(pending, openHeredoc{m[1] + m[2] + m[3] + m[4], s.StrictHeredoc && !indented})
				i += len(m[0])
				continue
			}
		}
		if s.Delimited != nil && !operand(text, i) {
			if open := s.Delimited.FindString(text[i:min(len(text), i+64)]); open != "" {
				end := delimited(text, i+len(open)-1)
				if end > 0 && strings.IndexByte("sty", open[0]) >= 0 {
					end = replacement(text, end)
				}
				if end < 0 {
					return stop(i)
				}
				literal(i, end)
				i = end
				continue
			}
		}
		if s.Slash && text[i] == '/' && expressionStart(text[:i]) {
			if end := slashed(text, i); end > 0 {
				literal(i, end)
				i = end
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

// Blank reports whether the file has nothing but comments and space.
func (c Code) Blank() bool { return c.Whole && !c.quoted && strings.TrimSpace(string(c.text)) == "" }

// longBracket returns the offset after the Lua long bracket that opens at from,
// or -1 when it never closes.
func longBracket(text string, from int) (end int, found bool) {
	if from >= len(text) || text[from] != '[' {
		return 0, false
	}
	body := from + 1
	for body < len(text) && text[body] == '=' {
		body++
	}
	if body >= len(text) || text[body] != '[' {
		return 0, false
	}
	closer := "]" + text[from+1:body] + "]"
	at := strings.Index(text[body:], closer)
	if at < 0 {
		return -1, true
	}
	return body + at + len(closer), true
}

// operand reports whether the text before an offset ends with a name or a
// value, so that the next character continues it or is an operator.
func operand(text string, at int) bool {
	return at > 0 && (isWord(text[at-1]) || strings.IndexByte("$@%&>)]}\"'", text[at-1]) >= 0)
}

// expressionStart reports whether a value can start after this text. Otherwise
// a slash divides.
func expressionStart(before string) bool {
	for i := len(before) - 1; i >= 0 && before[i] != '\n'; i-- {
		if before[i] != ' ' && before[i] != '\t' {
			return strings.IndexByte("(,=~![{|&;:?", before[i]) >= 0
		}
	}
	return true
}

var closers = map[byte]byte{'(': ')', '[': ']', '{': '}', '<': '>'}

// delimited returns the offset after the string whose delimiter stands at from,
// or -1 when it never closes. Brackets nest.
func delimited(text string, from int) int {
	open := text[from]
	if triple := strings.Repeat(string(open), 3); (open == '"' || open == '\'') && strings.HasPrefix(text[from:], triple) {
		if at := strings.Index(text[from+3:], triple); at >= 0 {
			return from + 3 + at + 3
		}
		return -1
	}
	end, nests := closers[open]
	if !nests {
		end = open
	}
	depth := 1
	for i := from + 1; i < len(text); i++ {
		switch {
		case text[i] == '\\':
			i++
		case text[i] == end:
			if depth--; depth == 0 {
				return i + 1
			}
		case nests && text[i] == open:
			depth++
		}
	}
	return -1
}

// replacement returns the offset after the second part of a Perl substitution
// such as s/a/b/ or s{a}{b}, whose first part ends at from.
func replacement(text string, from int) int {
	if strings.IndexByte(")]}>", text[from-1]) < 0 {
		return delimited(text, from-1)
	}
	for from < len(text) && strings.IndexByte(" \t\n", text[from]) >= 0 {
		from++
	}
	if from == len(text) {
		return -1
	}
	return delimited(text, from)
}

// slashed returns the offset after the regular expression that starts at from,
// or -1 when it does not close on its line.
func slashed(text string, from int) int {
	for i := from + 1; i < len(text) && text[i] != '\n'; i++ {
		switch text[i] {
		case '\\':
			i++
		case '/':
			return i + 1
		}
	}
	return -1
}

func lineLength(text string) int {
	if n := strings.IndexByte(text, '\n'); n >= 0 {
		return n
	}
	return len(text)
}

func isLetter(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }
func isWord(b byte) bool   { return isLetter(b) || b == '_' || b >= '0' && b <= '9' }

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
