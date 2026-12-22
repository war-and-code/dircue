package resolution

import (
	"fmt"
	"slices"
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
	units, _, limited := buildAdapters(adapterFiles(files), nil, AdapterLimits{Work: 3000})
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

func TestPythonNestedEmptyWorkspaceRemainsCompeting(t *testing.T) {
	files := map[string]string{
		"pyproject.toml":        "[project]\nname='root'\n[tool.uv.workspace]\nmembers=['nested']\n",
		"nested/pyproject.toml": "[project]\nname='nested'\n[tool.uv.workspace]\nmembers=[]\n",
	}
	units, unassigned := Adapters(adapterFiles(files), nil)
	if len(units) != 1 || units[0].ID != "python:pyproject.toml" || units[0].Coverage.LocalMembership != "partial" || len(unassigned) != 1 || unassigned[0].Path != "nested/pyproject.toml" || unassigned[0].Reason != "competing_roots" {
		t.Fatalf("nested workspace lost: units=%+v unassigned=%+v", units, unassigned)
	}
}

func TestPythonUnsupportedWorkspaceMembershipIsPartial(t *testing.T) {
	for _, pattern := range []string{"{a,b}", "../outside", "x"} {
		members := "members=['" + pattern + "']"
		if pattern == "x" {
			members = "members=[" + strings.Repeat("'x',", 129) + "]"
		}
		u := adapterUnit(t, map[string]string{"pyproject.toml": "[project]\nname='root'\n[tool.uv.workspace]\n" + members + "\n"}, "python:pyproject.toml")
		if u.Coverage.LocalMembership != "partial" || u.Fingerprint.Digest != "" {
			t.Fatalf("unsupported membership claimed complete: %+v", u)
		}
	}
}

func TestPythonLocalSourceBuildMetadata(t *testing.T) {
	files := map[string]string{"app/pyproject.toml": "[project]\nname='app'\n[tool.uv.sources]\nlib={path='../lib'}\n", "lib/pyproject.toml": "[project]\nname='lib'\n", "lib/setup.py": "from setuptools import setup\nsetup()\n", "lib/uv.lock": "version=1\n"}
	u := adapterUnit(t, files, "python:app/pyproject.toml")
	if !hasAdapterInput(u, "lib/setup.py") || hasAdapterInput(u, "lib/uv.lock") || u.Fingerprint.Digest != "" {
		t.Fatalf("local source build inputs wrong: %+v", u)
	}
}

func TestPythonInvalidWorkspaceShapeDoesNotEstablishMembership(t *testing.T) {
	u := adapterUnit(t, map[string]string{"pyproject.toml": "[project]\nname='root'\n[tool.uv.workspace]\nmembers=42\n"}, "python:pyproject.toml")
	if u.Coverage.LocalMembership != "partial" || u.Fingerprint.Digest != "" {
		t.Fatalf("invalid workspace accepted: %+v", u)
	}
}

func TestPythonUninspectedMemberCannotEstablishCompleteMembership(t *testing.T) {
	files := adapterFiles(map[string]string{"pyproject.toml": "[project]\nname='root'\n[tool.uv.workspace]\nmembers=['member']\n", "member/pyproject.toml": "[project]\nname='member'\n"})
	for i := range files {
		if files[i].Path == "member/pyproject.toml" {
			files[i].Status = "unreadable"
		}
	}
	units, _ := Adapters(files, nil)
	for _, u := range units {
		if u.ID == "python:pyproject.toml" {
			if u.Coverage.LocalMembership != "partial" {
				t.Fatalf("uninspected member: %+v", u)
			}
			return
		}
	}
	t.Fatal("missing workspace")
}

func BenchmarkPythonSharedSource(b *testing.B) {
	files := map[string]string{"shared/pyproject.toml": "[project]\nname='shared'\nversion='1'\n" + strings.Repeat("# shared package metadata\n", 1024)}
	for i := range 128 {
		files[fmt.Sprintf("p%03d/pyproject.toml", i)] = "[project]\nname='app'\nversion='1'\ndependencies=['shared']\n[tool.uv.sources]\nshared={path='../shared'}\n"
	}
	selected := adapterFiles(files)
	b.ReportAllocs()
	for b.Loop() {
		units, _, limited := buildAdapters(selected, nil, AdapterLimits{Work: DefaultWork})
		if limited || len(units) != 129 || len(units[0].Inputs) != 2 {
			b.Fatal("incomplete inventory")
		}
	}
}

func TestPythonUnmanagedWorkspaceCannotOwnMembers(t *testing.T) {
	files := map[string]string{"pyproject.toml": "[tool.uv]\nmanaged=false\n[tool.uv.workspace]\nmembers=['child']\n", "child/pyproject.toml": "[project]\nname='child'\n"}
	u := adapterUnit(t, files, "python:pyproject.toml")
	if len(u.Members) != 1 || u.Coverage.LocalMembership != "partial" || u.Fingerprint.Digest != "" {
		t.Fatalf("unmanaged workspace claimed members: %+v", u)
	}
	adapterUnit(t, files, "python:child/pyproject.toml")
}

func TestPythonConditionalPathsUseDeclarationSelection(t *testing.T) {
	files := map[string]string{"app/pyproject.toml": "[project]\nname='app'\n[tool.uv.sources]\nlib={path='../lib', extra='feature'}\n", "lib/pyproject.toml": "[project]\nname='lib'\n", "lib/setup.cfg": "[metadata]\nname=lib\n"}
	u := adapterUnit(t, files, "python:app/pyproject.toml")
	if !hasAdapterInput(u, "lib/setup.cfg") || u.Fingerprint.Digest != "" || !slices.Contains(u.ReasonCodes, "conditional_uv_source") {
		t.Fatalf("conditional package source: %+v", u)
	}
}
