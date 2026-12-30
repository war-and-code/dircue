// Package buildsys observes literal build declarations without evaluation.
package buildsys

import (
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

const MaxBytes = 1 << 20
const MaxFacts = 8192

// Fact is one bounded static observation. Condition is descriptive, never evaluated.
type Fact struct{ Kind, Name, Target, Condition, State string }

// Result contains observed facts and reasons why static extraction was incomplete.
type Result struct {
	Facts   []Fact
	Reasons []string
}

func (r *Result) add(f Fact) {
	if len(r.Facts) >= MaxFacts {
		r.reason("observation_limit")
		return
	}
	if f.State == "" {
		f.State = "declared"
	}
	r.Facts = append(r.Facts, f)
}
func (r *Result) reason(s string) {
	for _, v := range r.Reasons {
		if v == s {
			return
		}
	}
	r.Reasons = append(r.Reasons, s)
}

var literal = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+/-]*$`)

func safe(s string) bool {
	return len(s) > 0 && len(s) <= 256 && literal.MatchString(s) && !strings.Contains(s, "..") && !strings.HasPrefix(s, "/")
}

// Parse inspects selected bytes only and never opens files or executes code.
func Parse(name string, data []byte) Result {
	r := Result{Facts: []Fact{}, Reasons: []string{}}
	if len(data) > MaxBytes || !utf8.Valid(data) {
		r.reason("invalid_or_oversize")
		return r
	}
	switch path.Base(name) {
	case "Kbuild", "Makefile", "GNUmakefile", "makefile":
		parseMake(string(data), &r)
	case "Kconfig":
		parseKconfig(string(data), &r)
	case "CMakeLists.txt":
		parseCMake(string(data), &r)
	case "meson.build":
		parseMeson(string(data), &r)
	case "Makefile.am":
		parseAutomake(string(data), &r)
	case "configure.ac":
		parseAutoconf(string(data), &r)
	case "BUILD", "BUILD.bazel", "BUCK", "BUCK.v2":
		parseBazel(string(data), &r)
	}
	return r
}
