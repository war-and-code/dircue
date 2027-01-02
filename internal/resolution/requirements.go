package resolution

import (
	"bytes"
	"iter"
	"strings"
	"unicode"

	"github.com/war-and-code/dircue/v2/internal/declarations"
)

// RequirementsLinks uses the same target rules for selected reads and for
// recorded relationships. An empty target denotes an unsupported reference.
func RequirementsLinks(name string, data []byte) iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		for line := range bytes.Lines(data) {
			line = bytes.TrimSpace(line)
			if len(line) < 2 || line[0] != '-' {
				continue
			}
			kind, raw := declarations.PythonRequirementsDirective(string(line))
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
