package resolution

import (
	"bytes"
	"iter"
	"path"
	"strings"
	"unicode"

	"github.com/war-and-code/dircue/internal/declarations"
)

// RequirementsPath distinguishes standalone requirements environments from
// other text files that can contribute only through an explicit include.
func RequirementsPath(name string) (isText, isRoot bool) {
	if !strings.HasSuffix(name, ".txt") && !strings.HasSuffix(name, ".in") {
		return false, false
	}
	base := path.Base(name)
	return true, strings.HasPrefix(base, "requirements") || strings.HasPrefix(base, "constraints") || path.Base(path.Dir(name)) == "requirements"
}

// RequirementsLinks uses the same target rules for selected reads and for
// recorded relationships. An empty target denotes an unsupported reference.
func RequirementsLinks(name string, data []byte) iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		for line := range bytes.Lines(data) {
			line = bytes.TrimSpace(line)
			if len(line) < 2 || line[0] != '-' {
				continue
			}
			kind, raw := requirementsDirective(string(line))
			if kind == "" {
				continue
			}
			raw = strings.TrimSpace(raw)
			if before, _, ok := strings.Cut(raw, "#"); ok {
				if strings.HasSuffix(before, " ") || strings.HasSuffix(before, "\t") {
					raw = strings.TrimSpace(before)
				} else {
					raw = ""
				}
			}
			target := ""
			if len(raw) <= declarations.MaxStringBytes && !strings.ContainsAny(raw, "'\"") && strings.IndexFunc(raw, unicode.IsControl) < 0 {
				if t, ok := localTarget(name, raw, ""); ok && !declarations.InstalledNPM(t) {
					target = t
				}
			}
			if !yield(kind, target) {
				return
			}
		}
	}
}

func requirementsDirective(line string) (string, string) {
	for _, opt := range []struct{ short, long, kind string }{
		{"-r", "--requirement", "python-requirements-include"},
		{"-c", "--constraint", "python-constraint"},
	} {
		if raw, ok := strings.CutPrefix(line, opt.short); ok {
			return opt.kind, raw
		}
		if raw, ok := strings.CutPrefix(line, opt.long); ok {
			if raw == "" {
				return opt.kind, ""
			}
			if raw[0] == ' ' || raw[0] == '\t' || raw[0] == '=' {
				return opt.kind, raw[1:]
			}
		}
	}
	return "", ""
}
