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
	// Slash recognizes /regular expressions/ and variables such as $' and $/.
	Slash bool
	// Char starts a character such as ?" in Ruby or $" in Erlang. Ternary means
	// that it can also be the operator of a condition.
	Char    byte
	Ternary bool
	// LongBrackets recognizes the [==[ text ]==] of Lua at every level.
	LongBrackets bool
	// End matches the word at the start of some code after which the rest of the
	// file is data.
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
	// LineStart markers only count at the start of a line and as a whole word.
	// The line of the closing marker belongs to the span.
	LineStart bool
	// Interpolate opens code inside a string, up to the matching bracket.
	Interpolate string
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

// with adds the opener of interpolated code to a string.
func (p Span) with(interpolate string) Span {
	p.Interpolate = interpolate
	return p
}

// Syntaxes of the manifest languages. Plain text formats only have comments.
var (
	hashText  = &Syntax{Line: []string{"#"}}
	slashText = &Syntax{Line: []string{"//", "#"}}
	Python    = &Syntax{Line: []string{"#"}, Spans: []Span{longQuote(`"""`), longQuote("'''"), quote(`"`), quote("'")}}
	Ruby      = &Syntax{Line: []string{"#"}, Spans: []Span{{Open: "=begin", Close: "=end", Comment: true, LineStart: true}, longQuote(`"`).with("#{"), longQuote("'"), longQuote("`").with("#{")}, Heredoc: true, StrictHeredoc: true,
		Delimited: regexp.MustCompile(`^%(?:[qQwWiIrsx]?[^A-Za-z0-9])`), Slash: true, Char: '?', Ternary: true, End: regexp.MustCompile(`^__END__(?:\n|$)`)}
	perl = &Syntax{Line: []string{"#"}, Spans: []Span{longQuote(`"`), longQuote("'"), longQuote("`")}, Heredoc: true, StrictHeredoc: true, Pod: true,
		Delimited: regexp.MustCompile(`^(?:q[qwr]?|m|s|tr|y)(?:\s*[({\[<]|[^\w\s=,;)}])`), Slash: true, End: regexp.MustCompile(`^__(?:END|DATA)__(?:\W|$)`)}
	Elixir  = &Syntax{Line: []string{"#"}, Spans: []Span{longQuote(`"""`).with("#{"), longQuote("'''").with("#{"), longQuote(`"`).with("#{"), longQuote("'").with("#{")}, Delimited: regexp.MustCompile(`^~[A-Za-z]+[(\[{</|"']`), Char: '?'}
	erlang  = &Syntax{Line: []string{"%"}, Spans: []Span{longQuote(`"`), longQuote("'")}, Char: '$'}
	HCL     = &Syntax{Line: []string{"#", "//"}, Spans: []Span{comment("/*", "*/"), quote(`"`).with("${")}, Heredoc: true}
	Swift   = &Syntax{Line: []string{"//"}, Spans: []Span{nestedComment("/*", "*/"), raw(`#"""`, `"""#`), {Open: `#"`, Close: `"#`}, longQuote(`"""`).with(`\(`), quote(`"`).with(`\(`)}}
	nix     = &Syntax{Line: []string{"#"}, Spans: []Span{comment("/*", "*/"), {Open: "''", Close: "''", Multiline: true, Skip: []string{"'''", "''$", "''\\"}, Interpolate: "${"}, longQuote(`"`).with("${")}}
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

var podEnd = regexp.MustCompile(`\n=cut\b`)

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
	starts['_'] = starts['_'] || s.End != nil
	starts['$'] = starts['$'] || s.Slash
	starts[s.Char] = starts[s.Char] || s.Char != 0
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
	// Heredocs whose bodies start on the next line.
	var pending []openHeredoc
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
				if pending[0].closes(text[i:end]) {
					pending = pending[1:]
				}
				blank(i, end)
				i = min(end+1, len(text))
			}
			continue
		}
		lineStart := i == 0 || text[i-1] == '\n'
		if text[i] == '_' && (lineStart || s.Pod && !operand(text, i)) && s.End != nil && s.End.MatchString(text[i:min(len(text), i+16)]) {
			blank(i, len(text))
			return c
		}
		if s.Pod && lineStart && text[i] == '=' && i+1 < len(text) && isLetter(text[i+1]) {
			at := podEnd.FindStringIndex(text[i:])
			if at == nil {
				blank(i, len(text))
				return c // Perl accepts documentation up to the end of the file.
			}
			end := i + at[1]
			end += lineLength(text[end:])
			blank(i, end)
			i = end
			continue
		}
		if s.Slash && text[i] == '$' && i+1 < len(text) && !isWord(text[i+1]) && text[i+1] != '\n' {
			i += 2 // A variable such as $" or $#.
			continue
		}
		if s.Char != 0 && text[i] == s.Char && !operand(text, i) {
			if n := character(text[i:], s.Ternary); n > 0 && (!s.Ternary || expressionStart(text[:i])) {
				literal(i, i+n)
				i += n
				continue
			}
		}
		for _, p := range s.Spans {
			if !strings.HasPrefix(text[i:], p.Open) || p.LineStart && !lineStart {
				continue
			}
			if p.LineStart && !wholeWord(text, i+len(p.Open)) {
				continue
			}
			end, closed := p.end(s, text, i, 0)
			if !closed {
				return stop(i)
			}
			if p.LineStart {
				end += lineLength(text[end:])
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
		if s.Heredoc && !(s.StrictHeredoc && operand(text, i)) {
			if m := heredoc.FindStringSubmatch(text[i:min(len(text), i+128)]); m != nil {
				indented := m[0][2] == '-' || m[0][2] == '~'
				pending = append(pending, openHeredoc{word: m[1] + m[2] + m[3] + m[4], strict: s.StrictHeredoc, indented: indented})
				i += len(m[0])
				continue
			}
		}
		if s.Delimited != nil && !operand(text, i) {
			if open := s.Delimited.FindString(text[i:min(len(text), i+64)]); open != "" {
				percent, start := open[0] == '%', expressionStart(text[:i])
				if percent && !start && strings.IndexByte(" \t\n=", open[len(open)-1]) >= 0 {
					i++ // The remainder of a division.
					continue
				}
				end := delimited(text, i+len(open)-1)
				if end > 0 && strings.IndexByte("sty", open[0]) >= 0 {
					end = replacement(text, end)
				}
				// A percent sign after a name can also divide.
				if end < 0 || percent && !start && strings.Contains(text[i:end], "\n") {
					return stop(i)
				}
				literal(i, end)
				i = end
				continue
			}
		}
		if s.Slash && text[i] == '/' && !operand(text, i) {
			start := expressionStart(text[:i])
			if start || i+1 < len(text) && strings.IndexByte(" \t\n=", text[i+1]) < 0 {
				end := delimited(text, i)
				if end < 0 || !start && strings.Contains(text[i:end], "\n") {
					return stop(i)
				}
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

// openHeredoc is a heredoc whose closing word has not been seen yet.
type openHeredoc struct {
	word             string
	strict, indented bool
}

// closes reports whether a line ends the heredoc. Ruby and Perl accept nothing
// after the word, and space before it only with <<- or <<~.
func (h openHeredoc) closes(line string) bool {
	switch {
	case !h.strict:
		line = strings.TrimSpace(line)
	case h.indented:
		line = strings.TrimLeft(line, " \t")
	}
	return line == h.word
}

// character returns the length of a character such as ?" or $\n, or 0. Before
// a word, the mark of a language with conditions is an operator.
func character(text string, ternary bool) int {
	n := 2
	if strings.HasPrefix(text[1:], `\`) {
		n = 3
	}
	if len(text) < n || text[n-1] == '\n' || ternary && (strings.IndexByte(" \t", text[1]) >= 0 || len(text) > n && isWord(text[n])) {
		return 0
	}
	return n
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

// expressionStart reports whether a value has to start after this text.
// Otherwise a slash can divide.
func expressionStart(before string) bool {
	before = strings.TrimRight(before, " \t")
	if before == "" || strings.IndexByte("\n(,=~![{|&;:?<>+-*%^", before[len(before)-1]) >= 0 {
		return true
	}
	word := len(before)
	for word > 0 && isWord(before[word-1]) {
		word--
	}
	if word > 0 && strings.IndexByte(".$@:", before[word-1]) >= 0 {
		return false // A method, a variable or a symbol.
	}
	switch before[word:] {
	case "if", "elsif", "else", "unless", "while", "until", "when", "case", "in", "and", "or", "not", "return", "then", "do", "begin":
		return true
	}
	return false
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

func lineLength(text string) int {
	if n := strings.IndexByte(text, '\n'); n >= 0 {
		return n
	}
	return len(text)
}

// wholeWord reports whether no further character of a word follows.
func wholeWord(text string, at int) bool {
	return at >= len(text) || strings.IndexByte(" \t\n", text[at]) >= 0
}

func isLetter(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }
func isWord(b byte) bool   { return isLetter(b) || b == '_' || b >= '0' && b <= '9' }

// end returns the offset after the span that starts at from. An ordinary string
// has to close on its own line.
func (p *Span) end(s *Syntax, text string, from, level int) (int, bool) {
	depth := 1
	if level > maxInterpolation {
		return 0, false
	}
scan:
	for i := from + len(p.Open); i < len(text); {
		for _, skip := range p.Skip {
			if strings.HasPrefix(text[i:], skip) {
				i += len(skip)
				continue scan
			}
		}
		if p.Interpolate != "" && strings.HasPrefix(text[i:], p.Interpolate) {
			if i > from && text[i] == '$' && text[i-1] == '$' {
				i += len(p.Interpolate) // $${ is text.
				continue
			}
			next, closed := s.interpolation(text, i+len(p.Interpolate)-1, level)
			if !closed || !p.Multiline && strings.Contains(text[i:next], "\n") {
				return 0, false
			}
			i = next
			continue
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
		case strings.HasPrefix(text[i:], p.Close) && (!p.LineStart || text[i-1] == '\n' && wholeWord(text, i+len(p.Close))):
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

// maxInterpolation bounds strings inside the interpolated code of strings.
const maxInterpolation = 16

// interpolation returns the offset after the bracket that closes the one at
// from. Strings in between can contain further brackets.
func (s *Syntax) interpolation(text string, from, level int) (int, bool) {
	open, closer := text[from], closers[text[from]]
	depth := 0
next:
	for i := from; i < len(text); {
		switch text[i] {
		case open:
			depth++
		case closer:
			if depth--; depth == 0 {
				return i + 1, true
			}
		default:
			for _, p := range s.Spans {
				if p.LineStart || !strings.HasPrefix(text[i:], p.Open) {
					continue
				}
				end, closed := p.end(s, text, i, level+1)
				if !closed {
					return 0, false
				}
				i = end
				continue next
			}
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
