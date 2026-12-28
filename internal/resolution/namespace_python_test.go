package resolution

import (
	"fmt"
	"strings"
	"testing"
)

func TestPythonNamespaceAdditionalFacts(t *testing.T) {
	tests := []struct {
		name, path, content string
		want                []string
		partial             bool
	}{
		{"poetry", "pyproject.toml", "[tool.poetry.dependencies]\npython='^3'\ncorp-sdk='^1'\n[tool.poetry.dev-dependencies]\ncorp-test='^1'\n[tool.poetry.group.dev.dependencies]\ncorp-lint='^2'\n", []string{"corp-sdk", "corp-test", "corp-lint"}, false},
		{"poetry complex", "pyproject.toml", "[tool.poetry.dependencies]\ncorp-sdk={git='https://example.invalid/repo'}\n", []string{"corp-sdk"}, true},
		{"other dynamic tool", "pyproject.toml", "[tool.hatch.metadata]\nallow-direct-references=true\n", nil, true},
		{"include", "nested/base.in", "corp-sdk==1.2.3\n--constraint=limits.txt\n", []string{"corp-sdk"}, false},
		{"unsupported include option", "base.txt", "--index-url https://example.invalid\ncorp-sdk==1\n", []string{"corp-sdk"}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			work, text := 10000, 100000
			got := readPythonNamespaceFacts(AdapterFile{Path: tc.path, Data: []byte(tc.content)}, &work, &text)
			if got.partial != tc.partial || len(got.facts) != len(tc.want) {
				t.Fatalf("got %+v", got)
			}
			for _, name := range tc.want {
				found := false
				for _, fact := range got.facts {
					if fact.name == name && fact.kind == "python-dependency" {
						found = true
					}
				}
				if !found {
					t.Fatalf("missing %s: %+v", name, got)
				}
			}
		})
	}
}

func TestPythonNamespaceAdditionalFactsBudget(t *testing.T) {
	work, text := 1, 10000
	got := readPythonNamespaceFacts(AdapterFile{Path: "base.in", Data: []byte("corp-a\ncorp-b\n")}, &work, &text)
	if !got.partial || len(got.facts) != 1 {
		t.Fatalf("work limit: %+v", got)
	}
	work, text = 100, 1
	got = readPythonNamespaceFacts(AdapterFile{Path: "base.in", Data: []byte("corp-a\n")}, &work, &text)
	if !got.partial || len(got.facts) != 0 {
		t.Fatalf("text limit: %+v", got)
	}
	work, text = 100000, 1000000
	got = readPythonNamespaceFacts(AdapterFile{Path: "base.in", Data: []byte(strings.Repeat("corp-a\n", 2100))}, &work, &text)
	if !got.partial {
		t.Fatal("omitted declarations must be partial")
	}
}

func TestPythonNamespaceInvalidPoetryKeysConsumeWork(t *testing.T) {
	var input strings.Builder
	input.WriteString("[tool.poetry.dependencies]\n")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&input, "\"bad key %d\"='1'\n", i)
	}
	work, text := 5, 100000
	got := readPythonNamespaceFacts(AdapterFile{Path: "pyproject.toml", Data: []byte(input.String())}, &work, &text)
	if !got.partial || len(got.facts) != 0 {
		t.Fatalf("budget not enforced: %+v", got)
	}
}
