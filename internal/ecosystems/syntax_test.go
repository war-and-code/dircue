package ecosystems

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestSyntaxScan(t *testing.T) {
	word := regexp.MustCompile(`\bhit\b`)
	for _, test := range []struct {
		name         string
		syntax       *Syntax
		text         string
		found, whole bool
	}{
		{"python code", Python, "x = 1\nhit(1)\n", true, true},
		{"python comment", Python, "# hit\n", false, true},
		{"python string", Python, "x = 'hit'\n", false, true},
		{"python docstring", Python, "\"\"\"\nhit\n\"\"\"\n", false, true},
		{"python after docstrings", Python, "\"\"\"a\"\"\"\n\"\"\"b\"\"\"\nhit\n", true, true},
		{"quotes in a comment", Python, "# use \"\"\" here\nhit\n", true, true},
		{"escaped quote", Python, "x = 'it\\'s' ; hit\n", true, true},
		{"unclosed docstring", Python, "\"\"\"\nhit\n", false, false},
		{"unclosed string", Python, "x = 'a\nhit\n", false, false},
		{"ruby string over lines", Ruby, "x 'a\n  hit\n'\n", false, true},
		{"ruby after a string over lines", Ruby, "x 'a\n  b'\nhit\n", true, true},
		{"ruby heredoc", Ruby, "x = <<~TEXT\n  hit\nTEXT\n", false, true},
		{"ruby after heredoc", Ruby, "x = <<~TEXT\n  a\nTEXT\nhit\n", true, true},
		{"ruby block comment", Ruby, "=begin\nhit\n=end\n", false, true},
		{"nested comment", Swift, "/* /* */ hit */\n", false, true},
		{"after nested comment", Swift, "/* /* */ */ hit\n", true, true},
		{"flat comment", HCL, "/* /* */ hit\n", true, true},
		{"comment opener in a string", HCL, "a = \"s3:::x/*\"\nhit\n", true, true},
		{"nix string", nix, "x = ''\n  hit ''${a} ''' hit\n'';\n", false, true},
		{"lua long string", lua, "x = [[\nhit\n]]\n", false, true},
		{"after lua long string", lua, "x = [==[\n]]\n]==]\nhit\n", true, true},
		{"perl documentation", perl, "=pod\nhit\n=cut\n", false, true},
		{"after perl documentation", perl, "=head1 A\n\n=cut\nhit\n", true, true},
		{"opam comment", opam, "(* (* *) hit *)\n", false, true},
		{"windows lines", Python, "\"\"\"\r\nhit\r\n\"\"\"\r\n", false, true},
		{"only an opener", Swift, "/*", false, false},
		{"trailing escape", Python, "'\\", false, false},
		{"empty", Python, "", false, true},
	} {
		code := test.syntax.Scan([]byte(test.text))
		if found := code.Find(word, nil); found != test.found || code.Whole != test.whole {
			t.Errorf("%s: found %v whole %v", test.name, found, code.Whole)
		}
	}
}

// Every opener is read once, so repeated or unclosed ones stay cheap.
func TestSyntaxScanIsLinear(t *testing.T) {
	word := regexp.MustCompile(`\bhit\b`)
	syntaxes := map[*Syntax]string{}
	for _, m := range Managers {
		if m.Syntax != nil {
			syntaxes[m.Syntax] = m.ID
		}
	}
	for _, unit := range []string{`""" x`, "\"\"\"doc\"\"\"\n", "/*", "/* */", "(*", "<<A\n", "'", "=pod\n", "[[", "[==[", "''", "--[["} {
		text := []byte(strings.Repeat(unit, (1<<18)/len(unit)))
		for syntax, id := range syntaxes {
			start := time.Now()
			syntax.Scan(text).Find(word, nil)
			if spent := time.Since(start); spent > time.Second {
				t.Errorf("%s: %q took %s", id, unit, spent)
			}
		}
	}
}

func FuzzSyntaxScan(f *testing.F) {
	f.Add("x = <<~A\n'\\\nA\n/* */ \"\"\"")
	f.Fuzz(func(t *testing.T, text string) {
		for _, s := range []*Syntax{Python, Ruby, perl, HCL, Swift, nix, lua, opam, xml} {
			code := s.Scan([]byte(text))
			if want := strings.ReplaceAll(text, "\r\n", "\n"); len(code.text) != len(want) || strings.Count(string(code.text), "\n") != strings.Count(want, "\n") {
				t.Fatal("scanning moved the text")
			}
		}
	})
}
