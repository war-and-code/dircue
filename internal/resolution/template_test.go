package resolution

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestReadTemplate(t *testing.T) {
	mark := string(templateMark)
	for _, test := range []struct {
		name, text string
		want       map[string]any
		fails      bool
	}{
		{"empty", "", map[string]any{}, false},
		{"plain", "a: 1\n", map[string]any{"a": 1}, false},
		{"documents", "a: 1\nb: [x]\n---\na: 2\nb: [y]\nc: 3\n--- # note\n\n", map[string]any{"a": 1, "b": []any{"x", "y"}, "c": 3}, false},
		{"document after an empty value", "a:\n---\na: 2\n", map[string]any{"a": 2}, false},
		{"condition", "a: 1\n{{ if .x }}\nb: 2\n{{ else }}\nb: 3\n{{ end }}\nc: 4\n", map[string]any{"a": 1, "c": 4}, false},
		{"condition in a line", "a: 1{{ if .x }}2{{ end }}\n", map[string]any{"a": 1}, false},
		{"nested", "{{ range .x }}{{ with . }}a: 1{{ end }}\nb: 2\n{{ end }}c: 3\n", map[string]any{"c": 3}, false},
		{"same expression", "a: {{ .x }}\nb: {{- .x -}}\nc: {{ .y }}\n", map[string]any{"a": mark + "0", "b": mark + "0", "c": mark + "1"}, false},
		{"quoted expression", "a: \"{{ .x }}/b\"\n", map[string]any{"a": mark + "0/b"}, false},
		{"expression on its own line", "a: 1\n{{ toYaml .x }}\n", map[string]any{"a": 1}, false},
		{"comment and assignment", "{{/* a */}}{{ $x := 1 }}{{ $y, $z := 1 }}a: 1\n", map[string]any{"a": 1}, false},
		{"unreadable document", "a: 1\n---\nb: [\n---\nc: 2\n", map[string]any{"a": 1, "c": 2}, true},
		{"missing end", "a: 1\n{{ if .x }}\nb: 2\n", nil, true},
		{"end without a start", "a: 1\n{{ end }}\n", nil, true},
		{"too many documents", strings.Repeat("a: 1\n---\n", maxTemplateParts+1), nil, true},
		{"most documents", strings.Repeat("a: 1\n---\n", maxTemplateParts-1) + "b: 2\n", map[string]any{"a": 1, "b": 2}, false},
	} {
		got, err := readTemplate([]byte(test.text))
		if (err != nil) != test.fails || !(len(got) == 0 && len(test.want) == 0) && !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: %v %v", test.name, got, err)
		}
	}
}

func TestReadTemplateIsLinear(t *testing.T) {
	for _, unit := range []string{"{{", "}}", "{{ a }}", "{{ a }}\n", "{{ if }}", "{{ if }}{{ end }}", "{{ a }} x", "{{/*", "---\n", "{{ $a := ", "{{-", "{{ a }}    ", "{{ a }}{{ b }} "} {
		linear := false
		var small, large time.Duration
		for try := 0; try < 5 && !linear; try++ {
			spend := func(size int) time.Duration {
				text := strings.Repeat(unit, size/len(unit))
				start := time.Now()
				_, _ = certainText(text)
				return time.Since(start)
			}
			if large = spend(1 << 16); large < 50*time.Millisecond {
				linear = true
			} else {
				small = spend(1 << 14)
				linear = large < 10*small
			}
		}
		if !linear {
			t.Errorf("%q took %s, a quarter of it %s", unit, large, small)
		}
	}
}
