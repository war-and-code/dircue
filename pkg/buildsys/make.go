package buildsys

import (
	"bufio"
	"regexp"
	"slices"
	"strings"
)

var objectLine = regexp.MustCompile(`^obj-(y|m|\$\(CONFIG_([A-Za-z0-9_]+)\))\s*\+?=\s*(.*)$`)
var configLine = regexp.MustCompile(`^(?:menuconfig|config)\s+([A-Za-z0-9_]+)(?:\s|$)`)

// A rule can use one or two colons. Exclude :=, ::= and :::= assignments,
// including those prefixed by modifiers such as export or override.
func makeRule(line string) (string, string, bool) {
	targets, rest, found := strings.Cut(line, ":")
	rest = strings.TrimLeft(rest, ":")
	return strings.TrimSpace(targets), rest, found && !strings.HasPrefix(rest, "=")
}

func parseMake(src string, r *Result) {
	phony := map[string]bool{}
	var lines []string
	var pending strings.Builder
	// A .PHONY declaration can follow the target. Keep slices of the input
	// for the second pass and only copy lines that span a continuation.
	for raw := range strings.Lines(src) {
		if strings.HasPrefix(raw, "\t") && pending.Len() == 0 {
			continue
		}
		line, _, _ := strings.Cut(raw, "#")
		line = strings.TrimSpace(line)
		if part, continued := strings.CutSuffix(line, "\\"); continued {
			pending.WriteString(part)
			pending.WriteByte(' ')
			continue
		}
		if pending.Len() != 0 {
			pending.WriteString(line)
			line = strings.TrimSpace(pending.String())
			pending.Reset()
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, ".PHONY") {
			if left, names, ok := makeRule(line); ok && left == ".PHONY" {
				for n := range strings.FieldsSeq(names) {
					phony[n] = true
				}
			}
			continue
		}
		lines = append(lines, line)
	}
	if pending.Len() != 0 {
		r.reason("incomplete_continuation")
	}

	for _, line := range lines {
		if len(r.Facts) >= MaxFacts {
			r.reason("observation_limit")
			break
		}
		if strings.HasPrefix(line, "include ") || strings.HasPrefix(line, "-include ") {
			if strings.ContainsAny(line, "$%*") {
				r.reason("computed_include")
			} else {
				r.reason("unresolved_include")
			}
			continue
		}
		if m := objectLine.FindStringSubmatch(line); m != nil {
			// Retained facts must not pin the entire source buffer.
			condition := "y"
			if m[1] == "m" {
				condition = "m"
			} else if m[2] != "" {
				condition = "CONFIG_" + m[2]
			}
			for s := range strings.FieldsSeq(m[3]) {
				if len(r.Facts) >= MaxFacts {
					r.reason("observation_limit")
					return
				}
				if !safe(s) {
					r.reason("computed_object")
					continue
				}
				kind := "kbuild-object"
				if strings.HasSuffix(s, "/") {
					kind = "kbuild-subdir"
					s = strings.TrimSuffix(s, "/")
				} else if !strings.HasSuffix(s, ".o") {
					r.reason("unsupported_object")
					continue
				}
				r.add(Fact{Kind: kind, Name: strings.Clone(s), Condition: condition, State: "conditional"})
			}
			continue
		}
		if strings.HasPrefix(line, "obj-") {
			r.reason("unsupported_assignment")
			continue
		}
		targets, _, ok := makeRule(line)
		if !ok || strings.ContainsAny(line, "$%") {
			continue
		}
		names := strings.Fields(targets)
		if slices.ContainsFunc(names, func(name string) bool { return !safe(name) }) {
			continue
		}
		for _, name := range names {
			if !phony[name] {
				if len(r.Facts) >= MaxFacts {
					r.reason("observation_limit")
					return
				}
				r.add(Fact{Kind: "make-target", Name: strings.Clone(name), State: "conditional"})
			}
		}
	}
}
func parseKconfig(src string, r *Result) {
	s := bufio.NewScanner(strings.NewReader(src))
	s.Buffer(make([]byte, 4096), MaxBytes)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if strings.HasPrefix(line, "#") {
			continue
		}
		if m := configLine.FindStringSubmatch(line); m != nil {
			r.add(Fact{Kind: "kconfig-symbol", Name: m[1], State: "conditional"})
		}
	}
	if s.Err() != nil {
		r.reason("line_limit")
	}
}
