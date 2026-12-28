package dircuemap

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPythonNamespaceAdditionalInputs(t *testing.T) {
	for _, tc := range []struct {
		name, root, pattern string
		files               map[string]string
		want, partial       bool
	}{
		{"transitive include", "python:requirements.txt", "pypi:corp.*", map[string]string{"requirements.txt": "--requirement=base.txt\n", "base.txt": "-r sub/nested.in\n", "sub/nested.in": "corp-sdk==1.2.3\n"}, true, false},
		{"constraint only", "python:requirements.txt", "pypi:corp.*", map[string]string{"requirements.txt": "--constraint=constraints.txt\npublic==1\n", "constraints.txt": "corp-sdk==1.2.3\n"}, false, false},
		{"standalone constraint", "python:constraints.txt", "pypi:corp.*", map[string]string{"constraints.txt": "corp-sdk==1.2.3\n"}, false, false},
		{"dynamic", "python:pyproject.toml", "pypi:corp.*", map[string]string{"pyproject.toml": "[project]\nname='app'\ndynamic=['dependencies']\n"}, false, true},
		{"dynamic optional", "python:pyproject.toml", "pypi:corp.*", map[string]string{"pyproject.toml": "[project]\nname='app'\ndynamic=['optional-dependencies']\n"}, false, true},
		{"poetry with project", "python:pyproject.toml", "pypi:corp.*", map[string]string{"pyproject.toml": "[project]\nname='app'\n[tool.poetry.dependencies]\ncorp-sdk='^1'\n"}, true, false},
		{"poetry", "python:pyproject.toml", "pypi:corp.*", map[string]string{"pyproject.toml": "[build-system]\nrequires=['poetry-core']\nbuild-backend='poetry.core.masonry.api'\n[tool.poetry.dependencies]\npython='^3'\ncorp-sdk='^1'\n"}, true, false},
		{"other tool", "python:pyproject.toml", "pypi:corp.*", map[string]string{"pyproject.toml": "[project]\nname='app'\n[tool.pdm]\ndependencies=['corp-sdk']\n"}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name, content := range tc.files {
				p := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			doc, err := Build(t.Context(), root, Options{Source: "directory", NamespacePatterns: []string{tc.pattern}})
			if err != nil {
				t.Fatal(err)
			}
			var found bool
			for _, u := range doc.ResolutionUnits.Units {
				if u.ID != tc.root {
					continue
				}
				found = true
				if u.NamespaceEvidence == nil {
					t.Fatal("missing namespace evidence")
				}
				if (len(u.NamespaceEvidence.Matches) > 0) != tc.want {
					t.Fatalf("matches: %+v", u.NamespaceEvidence)
				}
				if tc.partial && u.NamespaceEvidence.Status != "partial" {
					t.Fatalf("status: %+v", u.NamespaceEvidence)
				}
				if !tc.partial && u.NamespaceEvidence.Status != "complete" {
					t.Fatalf("status: %+v coverage=%+v", u.NamespaceEvidence, u.Coverage)
				}
			}
			if !found {
				t.Fatalf("missing %s", tc.root)
			}
		})
	}
}
