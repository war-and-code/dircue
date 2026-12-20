package resolution

import (
	"fmt"
	"strings"
	"testing"
)

func TestPythonOverlappingEnvironmentsAndLocks(t *testing.T) {
	units, unassigned := Adapters(adapterFiles(map[string]string{
		"pyproject.toml": "[project]\nname='app'\nversion='1'\n", "uv.lock": "version=1\n", "Pipfile": "[packages]\nrequests='*'\n", "Pipfile.lock": "{}\n",
	}), nil)
	if len(unassigned) != 0 || len(units) != 2 {
		t.Fatalf("units=%+v unassigned=%+v", units, unassigned)
	}
	for _, u := range units {
		for _, in := range u.Inputs {
			if u.ID == "python:pyproject.toml" && in.Path == "Pipfile.lock" || u.ID == "python:Pipfile" && in.Path == "uv.lock" {
				t.Fatalf("wrong lock ownership: %+v", u)
			}
		}
	}
}

func TestPythonRequirementsLinksAndOutside(t *testing.T) {
	files := map[string]string{"requirements.txt": "-r sub/base.in\n--constraint=sub/limits.txt\n", "sub/base.in": "requests[security]>=2; python_version > '3.9'\n", "sub/limits.txt": "requests<3\n"}
	units, _ := Adapters(adapterFiles(files), nil)
	for _, u := range units {
		if u.ID == "python:requirements.txt" {
			if len(u.Inputs) != 3 {
				t.Fatalf("missing included files: %+v", u)
			}
			return
		}
	}
	t.Fatal("missing root")
}

func TestPythonInvalidRequirementsCannotFingerprint(t *testing.T) {
	for _, directive := range []string{"-r ../outside.txt", "-r pyproject.toml", "--constraint=/etc/passwd"} {
		units, _ := Adapters(adapterFiles(map[string]string{"requirements.txt": directive + "\n", "pyproject.toml": "[project]\nname='x'\n"}), nil)
		for _, u := range units {
			if u.ID == "python:requirements.txt" && (u.Fingerprint.Digest != "" || u.Coverage.LocalInputs != "partial") {
				t.Fatalf("%s: %+v", directive, u)
			}
		}
	}
}

func TestPythonStandaloneProjectsAreLinear(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < 100; i++ {
		files[fmt.Sprintf("p%03d/pyproject.toml", i)] = "[project]\nname='p'\n"
	}
	units, _, limited := buildAdapters(adapterFiles(files), nil, 3000)
	if limited || len(units) != 100 {
		t.Fatalf("limited=%v units=%d", limited, len(units))
	}
}

func TestPythonMalformedTOMLPartial(t *testing.T) {
	for _, input := range []string{"[project\nname='x'", "[project]\nname='x'\n" + strings.Repeat("a=1\n", 2)} {
		units, _ := Adapters(adapterFiles(map[string]string{"pyproject.toml": input}), nil)
		if len(units) != 1 || units[0].Fingerprint.Digest != "" {
			t.Fatalf("malformed accepted: %+v", units)
		}
	}
}

func TestPythonIncompleteAndConditionalSources(t *testing.T) {
	files := adapterFiles(map[string]string{"pyproject.toml": "[project]\nname='app'\n[tool.uv.sources]\nlib={path='lib', marker=\"sys_platform == 'linux'\"}\n", "lib/pyproject.toml": "[project]\nname='lib'\n"})
	for i := range files {
		if files[i].Path == "lib/pyproject.toml" {
			files[i].Status = "uninspected"
		}
	}
	units, _ := Adapters(files, nil)
	for _, u := range units {
		if u.ID == "python:pyproject.toml" {
			if u.Fingerprint.Digest != "" || u.Coverage.LocalInputs != "partial" {
				t.Fatalf("incomplete source accepted: %+v", u)
			}
			return
		}
	}
	t.Fatal("missing root")
}
