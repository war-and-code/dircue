package buildsys

import (
	"bufio"
	"regexp"
	"strings"
)

var objectLine = regexp.MustCompile(`^obj-(y|m|\$\(CONFIG_([A-Za-z0-9_]+)\))\s*\+?=\s*(.*)$`)
var makeTarget = regexp.MustCompile(`^([A-Za-z0-9_][A-Za-z0-9_.+/-]*(?:\s+[A-Za-z0-9_][A-Za-z0-9_.+/-]*)*)\s*:(?:[^=]|$)`)
var makeAssignment = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+/-]*\s*:{1,3}=`)
var makePhony = regexp.MustCompile(`^\.PHONY\s*:\s*(.*)$`)
var configLine = regexp.MustCompile(`^(?:menuconfig|config)\s+([A-Za-z0-9_]+)(?:\s|$)`)

func parseMake(src string, r *Result) {
	scanner := bufio.NewScanner(strings.NewReader(src))
	scanner.Buffer(make([]byte, 4096), MaxBytes)
	phony := map[string]bool{}
	lines := []string{}
	var pending strings.Builder
	for scanner.Scan() {
		raw := scanner.Text()
		if strings.HasPrefix(raw, "\t") && pending.Len() == 0 {
			continue
		}
		line := strings.TrimSpace(strings.SplitN(raw, "#", 2)[0])
		continued := strings.HasSuffix(line, "\\")
		if continued {
			line = strings.TrimSuffix(line, "\\")
		}
		pending.WriteString(line)
		pending.WriteByte(' ')
		if continued {
			continue
		}
		line = strings.TrimSpace(pending.String())
		pending.Reset()
		if m := makePhony.FindStringSubmatch(line); m != nil {
			for _, n := range strings.Fields(m[1]) {
				phony[n] = true
			}
		}
		lines = append(lines, line)
	}
	if pending.Len() != 0 {
		r.reason("incomplete_continuation")
	}

	if scanner.Err() != nil {
		r.reason("line_limit")
	}
	for _, line := range lines {
		if len(r.Facts) >= MaxFacts {
			r.reason("observation_limit")
			break
		}
		if line == "" {
			continue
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
			condition := m[1]
			if m[2] != "" {
				condition = "CONFIG_" + m[2]
			}
			for _, s := range strings.Fields(m[3]) {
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
				r.add(Fact{Kind: kind, Name: s, Condition: condition, State: "conditional"})
			}
			continue
		}
		if strings.HasPrefix(line, "obj-") {
			r.reason("unsupported_assignment")
			continue
		}
		if makeAssignment.MatchString(line) || strings.ContainsAny(line, "$%") {
			continue
		}
		if m := makeTarget.FindStringSubmatch(line); m != nil {
			for _, n := range strings.Fields(m[1]) {
				if safe(n) && !phony[n] && !strings.HasPrefix(n, ".") {
					r.add(Fact{Kind: "make-target", Name: n, State: "conditional"})
				}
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
