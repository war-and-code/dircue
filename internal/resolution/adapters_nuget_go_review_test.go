package resolution

import (
	"fmt"
	"reflect"
	"testing"
)

func reviewUnit(t *testing.T, files map[string]string, id string) Unit {
	t.Helper()
	units, _ := Adapters(adapterFiles(files), nil)
	for _, u := range units {
		if u.ID == id {
			return u
		}
	}
	t.Fatalf("unit %s not found: %+v", id, units)
	return Unit{}
}
func reviewHasInput(u Unit, name string) bool {
	for _, in := range u.Inputs {
		if in.Path == name {
			return true
		}
	}
	return false
}
func TestNugetReferencedProjectInputs(t *testing.T) {
	files := map[string]string{
		"app/App.csproj":           `<Project><ItemGroup><ProjectReference Include="../lib/Lib.csproj"/></ItemGroup></Project>`,
		"lib/Lib.csproj":           `<Project><PropertyGroup><TargetFrameworks>net8.0;net9.0</TargetFrameworks></PropertyGroup></Project>`,
		"Directory.Packages.props": `<Project/>`, "lib/Directory.Packages.props": `<Project/>`,
		"lib/Directory.Build.props": `<Project><Import Project="../shared/settings.props"/></Project>`, "shared/settings.props": `<Project/>`,
	}
	u := reviewUnit(t, files, "nuget:app/App.csproj")
	for _, name := range []string{"lib/Lib.csproj", "lib/Directory.Packages.props", "lib/Directory.Build.props", "shared/settings.props", "Directory.Packages.props"} {
		if !reviewHasInput(u, name) {
			t.Fatalf("missing %s: %+v", name, u.Inputs)
		}
	}
	before := u.Fingerprint.Digest
	files["lib/Directory.Packages.props"] = `<Project><ItemGroup/></Project>`
	after := reviewUnit(t, files, u.ID)
	if before == "" || before == after.Fingerprint.Digest {
		t.Fatalf("referenced project change missed: %+v", after)
	}
}
func TestNugetRedirectedImportsArePartial(t *testing.T) {
	for _, body := range []string{`<PropertyGroup><DirectoryBuildPropsPath>other.props</DirectoryBuildPropsPath></PropertyGroup>`, `<Import Project="other.props" Sdk="Example.Sdk"/>`} {
		u := reviewUnit(t, map[string]string{"app.csproj": "<Project>" + body + "</Project>", "other.props": "<Project/>"}, "nuget:app.csproj")
		if u.Fingerprint.Digest != "" {
			t.Fatalf("unqualified redirected import: %+v", u)
		}
	}
}
func TestGoReplacementContextAndWorkspace(t *testing.T) {
	files := map[string]string{"app/go.mod": "module example.test/app\ngo 1.23\nreplace example.test/lib => ../lib\n", "app/go.sum": "app sums\n", "lib/go.mod": "module example.test/lib\ngo 1.23\nreplace example.test/unused => ../missing\n", "lib/go.sum": "lib sums\n"}
	u := reviewUnit(t, files, "go:app/go.mod")
	if !reviewHasInput(u, "lib/go.mod") || !reviewHasInput(u, "app/go.sum") || reviewHasInput(u, "lib/go.sum") || u.Fingerprint.Status != "complete" {
		t.Fatalf("wrong replacement context: %+v", u)
	}
	files["go.work"] = "go 1.23\nuse (\n ./app\n ./lib\n)\n"
	u = reviewUnit(t, files, "go:go.work")
	if !reviewHasInput(u, "lib/go.sum") || !reviewHasInput(u, "missing/go.mod") || u.Fingerprint.Status != "partial" {
		t.Fatalf("workspace main module context missed: %+v", u)
	}
}
func TestGoOutsideWorkspaceMembershipPartial(t *testing.T) {
	u := reviewUnit(t, map[string]string{"go.work": "go 1.23\nuse ../outside\n"}, "go:go.work")
	if u.Coverage.LocalMembership != "partial" {
		t.Fatalf("membership falsely complete: %+v", u)
	}
}
func TestNugetGoDeterministicGeneratedInputs(t *testing.T) {
	for n := 0; n < 120; n++ {
		files := map[string]string{"app/App.csproj": `<Project><Import Project="../shared/config.props"/></Project>`, "shared/config.props": "<Project/>"}
		for i := 0; i < n%13; i++ {
			files[fmt.Sprintf("unused/%d/go.mod", i)] = fmt.Sprintf("module example.test/x%d\ngo 1.23\n", i)
		}
		a, ua := Adapters(adapterFiles(files), nil)
		rev := adapterFiles(files)
		for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
			rev[i], rev[j] = rev[j], rev[i]
		}
		b, ub := Adapters(rev, nil)
		if !reflect.DeepEqual(a, b) || !reflect.DeepEqual(ua, ub) {
			t.Fatalf("non deterministic run %d", n)
		}
		u := reviewUnit(t, files, "nuget:app/App.csproj")
		if !reviewHasInput(u, "shared/config.props") {
			t.Fatal("missing import")
		}
	}
}

func TestNugetMalformedDocumentDoesNotClaimComplete(t *testing.T) {
	for _, input := range []string{`<Project/><Project/>`, `<Project/>junk`, `<Project xmlns="urn:not-msbuild"/>`, `<Project><Import Project="a.props" Project="b.props"/></Project>`, `<Project xmlns="http://schemas.microsoft.com/developer/msbuild/2003"><ItemGroup xmlns=""/></Project>`, `<!DOCTYPE Project><Project/>`} {
		u := reviewUnit(t, map[string]string{"app.csproj": input}, "nuget:app.csproj")
		if u.Fingerprint.Status != "partial" {
			t.Fatalf("malformed or foreign XML claimed complete: %+v", u)
		}
	}
}

func TestNugetImportedProjectReferenceRemainsQualified(t *testing.T) {
	files := map[string]string{
		"app/App.csproj":          `<Project><Import Project="../common/references.props"/></Project>`,
		"common/references.props": `<Project><ItemGroup><ProjectReference Include="../lib/Lib.csproj"/></ItemGroup></Project>`,
		"lib/Lib.csproj":          `<Project/>`,
	}
	u := reviewUnit(t, files, "nuget:app/App.csproj")
	if u.Fingerprint.Status != "partial" {
		t.Fatalf("imported item path inferred without project context: %+v", u)
	}
}

func TestNuGetConventionalLockAndWindowsPaths(t *testing.T) {
	files := map[string]string{
		"src/My App.csproj":             `<Project><Import Project="..\config\common.props"/><ItemGroup><ProjectReference Include="..\lib\Lib.csproj"/></ItemGroup></Project>`,
		"src/packages.My_App.lock.json": `{"version":1,"dependencies":{"net8.0":{}}}`,
		"src/packages.lock.json":        "other project",
		"config/common.props":           "<Project/>", "lib/Lib.csproj": "<Project/>",
	}
	u := reviewUnit(t, files, "nuget:src/My App.csproj")
	if u.Fingerprint.Status != "complete" || !reviewHasInput(u, "src/packages.My_App.lock.json") || reviewHasInput(u, "src/packages.lock.json") || !reviewHasInput(u, "config/common.props") || !reviewHasInput(u, "lib/Lib.csproj") {
		t.Fatalf("wrong inputs: %+v", u)
	}
	delete(files, "src/packages.My_App.lock.json")
	if after := reviewUnit(t, files, u.ID); !reviewHasInput(after, "src/packages.lock.json") || after.Fingerprint.Digest != "" {
		t.Fatalf("missing generic fallback: %+v", after)
	}
}

func TestGoMissingMemberIsAnUnobservedInput(t *testing.T) {
	u := reviewUnit(t, map[string]string{"go.work": "go 1.23\nuse ./missing\n"}, "go:go.work")
	if u.Fingerprint.Status != "partial" || u.Coverage.LocalMembership != "partial" || !reviewHasInput(u, "missing/go.mod") || len(u.Relationships) != 1 || len(u.Members) != 1 {
		t.Fatalf("missing use target: %+v", u)
	}
}
