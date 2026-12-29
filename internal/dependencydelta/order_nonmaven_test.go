package dependencydelta

import (
	"fmt"
	"strings"
	"testing"
)

func TestNonMavenMixedDeclarationOrder(t *testing.T) {
	for _, tc := range []struct {
		eco, name string
		makeFile  func(...string) string
	}{
		{"python", "requirements.txt", func(v ...string) string { return strings.Join(v, "\n") + "\n" }},
		{"gradle", "build.gradle.kts", func(v ...string) string {
			var b strings.Builder
			b.WriteString("dependencies {\n")
			for _, s := range v {
				fmt.Fprintf(&b, " implementation(\"g:%s:1\")\n", s)
			}
			b.WriteString("}\n")
			return b.String()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cases := []struct {
				a, b    []string
				changed bool
			}{
				{[]string{"a", "b", "c"}, []string{"b", "a", "c", "d"}, true},
				{[]string{"a", "b", "c"}, []string{"c", "b"}, true},
				{[]string{"a", "b"}, []string{"a", "c", "b"}, false},
				{[]string{"a", "b", "c"}, []string{"a", "c"}, false},
			}
			for _, c := range cases {
				a, x := saved(t, tc.eco, tc.name, tc.makeFile(c.a...))
				b, y := saved(t, tc.eco, tc.name, tc.makeFile(c.b...))
				d := Compare(a, b, x, y, Limits{})
				if signal(d, "declaration_order_changed") != c.changed {
					t.Fatalf("%v -> %v: %+v", c.a, c.b, d)
				}
			}
		})
	}
}

func TestNonMavenOrderAmbiguityAndCaps(t *testing.T) {
	a, x := saved(t, "python", "requirements.txt", "a==1\na==1\nb==1\n")
	b, y := saved(t, "python", "requirements.txt", "b==1\na==1\na==1\n")
	d := Compare(a, b, x, y, Limits{})
	if !signal(d, "declaration_order_unknown") || d.Coverage != "partial" {
		t.Fatalf("duplicates: %+v", d)
	}
	var lines []string
	for i := 0; i < 129; i++ {
		lines = append(lines, fmt.Sprintf("pkg%d==1", i))
	}
	a, x = saved(t, "python", "requirements.txt", strings.Join(lines, "\n"))
	lines[0], lines[1] = lines[1], lines[0]
	lines = append(lines, "new==1")
	b, y = saved(t, "python", "requirements.txt", strings.Join(lines, "\n"))
	d = Compare(a, b, x, y, Limits{})
	if !signal(d, "declaration_order_unknown") || d.Coverage != "partial" {
		t.Fatalf("capped mixed edit: %+v", d)
	}
}
