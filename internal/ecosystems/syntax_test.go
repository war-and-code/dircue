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
		{"ruby percent string", Ruby, "x = %q{\nhit {a}\nhit\n}\n", false, true},
		{"after ruby percent string", Ruby, "x = %w[a [b] \\]]\nhit\n", true, true},
		{"ruby remainder", Ruby, "x = 7 % 3\nhit %\n", true, true},
		{"ruby plain heredoc ends at the margin", Ruby, "x = <<TEXT\n  TEXT\nhit\nTEXT\n", false, true},
		{"ruby dash heredoc ends anywhere", Ruby, "x = <<-TEXT\n  TEXT\nhit\n", true, true},
		{"terraform heredoc ends anywhere", HCL, "x = <<EOT\na\n  EOT\nhit\n", true, true},
		{"ruby quote in a pattern", Ruby, "x =~ /\"/\ny \"\nhit\n\"\n", false, true},
		{"ruby division", Ruby, "x = a / b\nhit / c\n", true, true},
		{"ruby data", Ruby, "a\n__END__\nhit\n", false, true},
		{"ruby unclosed percent string", Ruby, "x = %q{\nhit\n", false, false},
		{"perl quote operators", perl, "x q{\nhit\n}; y qw(\nhit\n);\n", false, true},
		{"perl substitution", perl, "$x =~ s/a/\"/;\nhit\n", true, true},
		{"perl substitution with brackets", perl, "$x =~ s{a} {\"};\nhit\n", true, true},
		{"perl hash key", perl, "{ q => 1 }\nhit\n", true, true},
		{"elixir sigil", Elixir, "x ~S(\nhit\n)\n", false, true},
		{"elixir sigil with quotes", Elixir, "x ~s\"\"\"\nhit \"\n\"\"\"\nhit\n", true, true},
		{"swift raw string", Swift, "x = #\"a \"b\"#\nhit\n", true, true},
		{"lua long comment at any level", lua, "--[===[\nhit\n]==]\n]===]\n", false, true},
		{"after lua long comment", lua, "--[===[ a ]===]\nhit\n", true, true},
		{"lua index", lua, "a[b[1]] = 1\nhit\n", true, true},
		{"unclosed lua long string", lua, "x = [=[\nhit\n]]\n", false, false},
		// Ruby and Perl cases that an earlier scanner read differently from the
		// languages themselves.
		{"ruby percent string with any mark", Ruby, "x = %~\nhit\n~\n", false, true},
		{"after ruby percent string with any mark", Ruby, "x = %-a\n-\nhit\n", true, true},
		{"ruby percent string with space", Ruby, "x = %\nhit\n", false, true},
		{"ruby percent string or remainder", Ruby, "x %~\nhit\n~\n", false, false},
		{"ruby remainder without space", Ruby, "x = a %b\nhit\n", true, true},
		{"ruby pattern over lines", Ruby, "x = /\nhit\n/\n", false, true},
		{"ruby pattern after a keyword", Ruby, "x if /\nhit\n/ =~ y\n", false, true},
		{"ruby pattern after a method", Ruby, "x.if /\n2\nhit\n", true, true},
		{"ruby pattern or division", Ruby, "x /a\nhit/\n", false, false},
		{"ruby similar comment marker", Ruby, "=begin\n=endnote\nhit\n=end\n", false, true},
		{"ruby text after a comment", Ruby, "=begin\n=end hit\n", false, true},
		{"after ruby text after a comment", Ruby, "=begin\n=end x\nhit\n", true, true},
		{"ruby heredoc with trailing space", Ruby, "x = <<~TEXT\n TEXT \nhit\nTEXT\n", false, true},
		{"ruby append is no heredoc", Ruby, "x<<TEXT\nhit\n", true, true},
		{"ruby string in interpolation", Ruby, "x = \"#{\"\nhit\n\"}\"\n", false, true},
		{"after ruby interpolation", Ruby, "x = \"#{y[\"}\"]}\"\nhit\n", true, true},
		{"ruby unclosed interpolation", Ruby, "x = \"#{\"\nhit\n", false, false},
		{"ruby character", Ruby, "x = ?\"\ny = \"\nhit\n\"\n", false, true},
		{"ruby condition", Ruby, "x = y ? \"a\" : z\nhit\n", true, true},
		{"ruby command", Ruby, "x = `\nhit\n`\n", false, true},
		{"ruby variable of punctuation", Ruby, "x = $\"\nhit\n", true, true},
		{"perl data after code", perl, "x; __END__ y\nhit\n", false, true},
		{"perl name with an end", perl, "x__END__\nhit\n", true, true},
		{"perl similar documentation end", perl, "=pod\n=cutter\nhit\n=cut\n", false, true},
		{"perl text after documentation", perl, "=pod\n=cut hit\n", false, true},
		{"perl pattern after a function", perl, "x = split /\"/, $y\nhit\n", true, true},
		{"perl last index", perl, "x = $#y;\nhit\n", true, true},
		{"elixir character", Elixir, "x = [?\", ?\\\"]\nhit\n", true, true},
		{"elixir name with a question mark", Elixir, "x?(\"a\")\nhit\n", true, true},
		{"erlang character", erlang, "x = $\".\nhit\n", true, true},
		{"terraform template", HCL, "x = \"${y(\"}\")}\"\nhit\n", true, true},
		{"terraform dollar sign", HCL, "x = \"$${\"\nhit\n", true, true},
		{"swift interpolation", Swift, "x = \"\\(y(\")\"))\"\nhit\n", true, true},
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

// Every opener is read once, so repeated or unclosed ones stay cheap. Four
// times the text may take about four times as long, never sixteen times.
func TestSyntaxScanIsLinear(t *testing.T) {
	word := regexp.MustCompile(`\bhit\b`)
	syntaxes := map[*Syntax]string{}
	for _, m := range Managers {
		if m.Syntax != nil {
			syntaxes[m.Syntax] = m.ID
		}
	}
	spend := func(syntax *Syntax, unit string, size int) time.Duration {
		text := []byte(strings.Repeat(unit, size/len(unit)))
		start := time.Now()
		syntax.Scan(text).Find(word, nil)
		return time.Since(start)
	}
	for _, unit := range []string{"%q{", "%q{}", "q{", "s{a}", "~s(", "[====", "--[==", "/", "(/", "= /a\n", "<<-A", `""" x`, "\"\"\"doc\"\"\"\n", "/*", "/* */", "(*", "<<A\n", "'", "=pod\n", "[[", "[==[", "''", "--[[", "\"#{", "\"#{\"", "\"#{}\"", "${", "\"${\"", "?\"", "$\"", "_", "__END__", "%~", "% ", "=begin\n", "`", "\n=cu"} {
		for syntax, id := range syntaxes {
			// A busy machine can slow down one try, but not all of them.
			linear := false
			var small, large time.Duration
			for try := 0; try < 5 && !linear; try++ {
				large = spend(syntax, unit, 1<<16)
				if linear = large < 50*time.Millisecond; !linear {
					small = spend(syntax, unit, 1<<14)
					linear = large < 10*small
				}
			}
			if !linear {
				t.Errorf("%s: %q took %s, a quarter of it %s", id, unit, large, small)
			}
		}
	}
}

func TestBlank(t *testing.T) {
	for text, want := range map[string]bool{"": true, " \n# a\n\n": true, "a": false, "\"\"\"\na\n\"\"\"\n": false, "''": false, "\"\"\"a": false} {
		if got := Python.Scan([]byte(text)).Blank(); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func FuzzSyntaxScan(f *testing.F) {
	f.Add("x = <<~A\n'\\\nA\n/* */ \"\"\"")
	f.Fuzz(func(t *testing.T, text string) {
		for _, s := range []*Syntax{Python, Ruby, perl, Elixir, HCL, Swift, nix, lua, opam, xml} {
			code := s.Scan([]byte(text))
			if want := strings.ReplaceAll(text, "\r\n", "\n"); len(code.text) != len(want) || strings.Count(string(code.text), "\n") != strings.Count(want, "\n") {
				t.Fatal("scanning moved the text")
			}
		}
	})
}
