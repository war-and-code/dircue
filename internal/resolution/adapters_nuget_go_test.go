package resolution

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestNuGetReferencedProjectInputs(t *testing.T) {
	files := map[string]string{
		"app/App.csproj":           `<Project><ItemGroup><ProjectReference Include="../lib/Lib.csproj"/></ItemGroup></Project>`,
		"lib/Lib.csproj":           `<Project><PropertyGroup><TargetFrameworks>net8.0;net9.0</TargetFrameworks></PropertyGroup></Project>`,
		"Directory.Packages.props": `<Project/>`, "lib/Directory.Packages.props": `<Project/>`,
		"lib/Directory.Build.props": `<Project><Import Project="../shared/settings.props"/></Project>`, "shared/settings.props": `<Project/>`,
	}
	u := adapterUnit(t, files, "nuget:app/App.csproj")
	for _, name := range []string{"lib/Lib.csproj", "lib/Directory.Packages.props", "lib/Directory.Build.props", "shared/settings.props", "Directory.Packages.props"} {
		if !hasAdapterInput(u, name) {
			t.Fatalf("missing %s: %+v", name, u.Inputs)
		}
	}
	before := u.Fingerprint.Digest
	files["lib/Directory.Packages.props"] = `<Project><ItemGroup/></Project>`
	after := adapterUnit(t, files, u.ID)
	if before == "" || before == after.Fingerprint.Digest {
		t.Fatalf("referenced project change missed: %+v", after)
	}
}

func TestNuGetRedirectedImportsArePartial(t *testing.T) {
	for _, body := range []string{`<PropertyGroup><DirectoryBuildPropsPath>other.props</DirectoryBuildPropsPath></PropertyGroup>`, `<Import Project="other.props" Sdk="Example.Sdk"/>`} {
		u := adapterUnit(t, map[string]string{"app.csproj": "<Project>" + body + "</Project>", "other.props": "<Project/>"}, "nuget:app.csproj")
		if u.Fingerprint.Digest != "" {
			t.Fatalf("unqualified redirected import: %+v", u)
		}
	}
}

func TestGoReplacementContextAndWorkspace(t *testing.T) {
	files := map[string]string{"app/go.mod": "module example.test/app\ngo 1.23\nreplace example.test/lib => ../lib\n", "app/go.sum": "app sums\n", "lib/go.mod": "module example.test/lib\ngo 1.23\nreplace example.test/unused => ../missing\n", "lib/go.sum": "lib sums\n"}
	u := adapterUnit(t, files, "go:app/go.mod")
	if !hasAdapterInput(u, "lib/go.mod") || !hasAdapterInput(u, "app/go.sum") || hasAdapterInput(u, "lib/go.sum") || u.Fingerprint.Status != "complete" {
		t.Fatalf("wrong replacement context: %+v", u)
	}
	files["go.work"] = "go 1.23\nuse (\n ./app\n ./lib\n)\n"
	u = adapterUnit(t, files, "go:go.work")
	if !hasAdapterInput(u, "lib/go.sum") || !hasAdapterInput(u, "missing/go.mod") || u.Fingerprint.Status != "partial" {
		t.Fatalf("workspace main module context missed: %+v", u)
	}
}

func TestGoOutsideWorkspaceMembershipPartial(t *testing.T) {
	u := adapterUnit(t, map[string]string{"go.work": "go 1.23\nuse ../outside\n"}, "go:go.work")
	if u.Coverage.LocalMembership != "partial" {
		t.Fatalf("membership falsely complete: %+v", u)
	}
}

func TestNuGetGoDeterministicGeneratedInputs(t *testing.T) {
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
		u := adapterUnit(t, files, "nuget:app/App.csproj")
		if !hasAdapterInput(u, "shared/config.props") {
			t.Fatal("missing import")
		}
	}
}

func TestNuGetMalformedDocumentDoesNotClaimComplete(t *testing.T) {
	for _, input := range []string{`<Project/><Project/>`, `<Project/>junk`, `<Project xmlns="urn:not-msbuild"/>`, `<Project><Import Project="a.props" Project="b.props"/></Project>`, `<Project xmlns="http://schemas.microsoft.com/developer/msbuild/2003"><ItemGroup xmlns=""/></Project>`, `<!DOCTYPE Project><Project/>`} {
		u := adapterUnit(t, map[string]string{"app.csproj": input}, "nuget:app.csproj")
		if u.Fingerprint.Status != "partial" {
			t.Fatalf("malformed or foreign XML claimed complete: %+v", u)
		}
	}
}

func TestNuGetImportedProjectReferenceRemainsQualified(t *testing.T) {
	files := map[string]string{
		"app/App.csproj":          `<Project><Import Project="../common/references.props"/></Project>`,
		"common/references.props": `<Project><ItemGroup><ProjectReference Include="../lib/Lib.csproj"/></ItemGroup></Project>`,
		"lib/Lib.csproj":          `<Project/>`,
	}
	u := adapterUnit(t, files, "nuget:app/App.csproj")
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
	u := adapterUnit(t, files, "nuget:src/My App.csproj")
	if u.Fingerprint.Status != "complete" || !hasAdapterInput(u, "src/packages.My_App.lock.json") || hasAdapterInput(u, "src/packages.lock.json") || !hasAdapterInput(u, "config/common.props") || !hasAdapterInput(u, "lib/Lib.csproj") {
		t.Fatalf("wrong inputs: %+v", u)
	}
	delete(files, "src/packages.My_App.lock.json")
	if after := adapterUnit(t, files, u.ID); !hasAdapterInput(after, "src/packages.lock.json") || after.Fingerprint.Digest != "" {
		t.Fatalf("missing generic fallback: %+v", after)
	}
}

func TestGoMissingMemberIsAnUnobservedInput(t *testing.T) {
	u := adapterUnit(t, map[string]string{"go.work": "go 1.23\nuse ./missing\n"}, "go:go.work")
	if u.Fingerprint.Status != "partial" || u.Coverage.LocalMembership != "partial" || !hasAdapterInput(u, "missing/go.mod") || len(u.Relationships) != 1 || len(u.Members) != 1 {
		t.Fatalf("missing use target: %+v", u)
	}
}

func TestNuGetAmbiguousConventionalLocksArePartial(t *testing.T) {
	lock := `{"version":1,"dependencies":{"net8.0":{}}}`
	for _, files := range []map[string]string{
		{"A.csproj": "<Project/>", "B.csproj": "<Project/>", "packages.lock.json": lock},
		{"A B.csproj": "<Project/>", "A_B.csproj": "<Project/>", "packages.A_B.lock.json": lock},
		{"A.csproj": "<Project/>", "Packages.lock.json": lock},
	} {
		for name := range files {
			if !nugetProject(name) {
				continue
			}
			u := adapterUnit(t, files, "nuget:"+name)
			if u.Fingerprint.Status != "partial" {
				t.Errorf("%s falsely complete with ambiguous lock: %+v", name, u)
			}
		}
	}
}

func TestNuGetConfigurationCaseAmbiguity(t *testing.T) {
	for _, filename := range []string{"directory.packages.props", "directory.build.props", "NUGET.CONFIG"} {
		body := "<Project/>"
		if filename == "NUGET.CONFIG" {
			body = "<configuration/>"
		}
		u := adapterUnit(t, map[string]string{"app.csproj": "<Project/>", filename: body}, "nuget:app.csproj")
		if u.Fingerprint.Status != "partial" || !hasAdapterInput(u, filename) {
			t.Errorf("unqualified or omitted variant %s: %+v", filename, u)
		}
	}
}

func TestNuGetCaseVariantSpecificLockKeepsGenericFallback(t *testing.T) {
	lock := `{"version":1,"dependencies":{"net8.0":{}}}`
	files := map[string]string{"App.csproj": "<Project/>", "packages.app.lock.json": lock, "packages.lock.json": lock}
	u := adapterUnit(t, files, "nuget:App.csproj")
	if u.Fingerprint.Status != "partial" || !hasAdapterInput(u, "packages.app.lock.json") || !hasAdapterInput(u, "packages.lock.json") {
		t.Fatalf("case-sensitive fallback lost: %+v", u)
	}
}

func TestNuGetCaseDependentOwnersAndAncestorFallbacks(t *testing.T) {
	lock := `{"version":1,"dependencies":{"net8.0":{}}}`
	files := map[string]string{
		"src/App.csproj": "<Project/>", "src/Other.csproj": "<Project/>",
		"src/packages.app.lock.json": lock, "src/packages.lock.json": lock,
	}
	other := adapterUnit(t, files, "nuget:src/Other.csproj")
	if other.Fingerprint.Status != "partial" {
		t.Fatalf("generic lock may also belong to App on case-sensitive hosts: %+v", other)
	}
	for _, pair := range [][2]string{{"GLOBAL.json", "global.json"}, {"directory.packages.props", "Directory.Packages.props"}} {
		u := adapterUnit(t, map[string]string{"src/App.csproj": "<Project/>", "src/" + pair[0]: "<Project/>", pair[1]: "<Project/>"}, "nuget:src/App.csproj")
		if u.Fingerprint.Status != "partial" || !hasAdapterInput(u, "src/"+pair[0]) || !hasAdapterInput(u, pair[1]) {
			t.Errorf("lost case-sensitive fallback for %s: %+v", pair[0], u)
		}
	}
}

// BenchmarkNuGetSharedImports measures a 128-project repository with a
// central package file and one explicit import shared by all projects.
func BenchmarkNuGetSharedImports(b *testing.B) {
	files := make(map[string]string, 130)
	var central strings.Builder
	central.WriteString("<Project><ItemGroup>")
	for i := 0; i < 128; i++ {
		fmt.Fprintf(&central, `<PackageVersion Include="Example.Package%03d" Version="1.2.3"/>`, i)
	}
	central.WriteString("</ItemGroup></Project>")
	files["Directory.Packages.props"] = central.String()
	files["shared/common.props"] = `<Project><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup></Project>`
	for i := 0; i < 128; i++ {
		files[fmt.Sprintf("src/project%03d/project%03d.csproj", i, i)] = `<Project Sdk="Microsoft.NET.Sdk"><Import Project="../../shared/common.props"/></Project>`
	}
	input := adapterFiles(files)
	units, unassigned, limited := buildAdapters(input, nil, AdapterLimits{Work: DefaultWork})
	if limited || len(units) != 128 || len(unassigned) != 0 {
		b.Fatalf("unexpected inventory: units=%d unassigned=%d limited=%t", len(units), len(unassigned), limited)
	}
	for _, u := range units {
		if u.Fingerprint.Status != "complete" || len(u.Inputs) != 3 || len(u.Relationships) != 1 {
			b.Fatalf("unexpected unit: %+v", u)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		buildAdapters(input, nil, AdapterLimits{Work: DefaultWork})
	}
}

func TestNuGetSharedImportReplaysEvidenceAtWorkLimit(t *testing.T) {
	for _, body := range []string{
		"<Project><ItemGroup><PackageVersion Include='x' Version='1'/></ItemGroup></Project>",
		"<Project><Import Project='common.props' Condition='x'/></Project><Project/>",
		"<Project><Import Project='common.props'/><PropertyGroup><NuGetLockFilePath>custom</NuGetLockFilePath></PropertyGroup></Project>",
	} {
		run := func(second string, work int) ([]Unit, bool) {
			files := map[string]string{"A.csproj": "<Project><Import Project='a.props'/></Project>", "B.csproj": "<Project><Import Project='" + second + "'/></Project>", "a.props": body, "b.props": body, "common.props": "<Project/>"}
			units, _, limited := buildAdapters(adapterFiles(files), nil, AdapterLimits{Work: work})
			return units, limited
		}
		sharedBoundary, copiesBoundary := 0, 0
		for work := 1; work <= 100; work++ {
			shared, sl := run("a.props", work)
			copies, cl := run("b.props", work)
			if !sl && sharedBoundary == 0 {
				sharedBoundary = work
			}
			if !cl && copiesBoundary == 0 {
				copiesBoundary = work
			}
			if !sl && !cl {
				a, b := shared[1], copies[1]
				if !reflect.DeepEqual(a.ReasonCodes, b.ReasonCodes) || a.Coverage != b.Coverage || len(a.Inputs) != len(b.Inputs) || len(a.Relationships) != len(b.Relationships) {
					t.Fatalf("shared replay lost evidence at %d: %+v vs %+v", work, a, b)
				}
			}
		}
		if sharedBoundary == 0 || copiesBoundary == 0 || sharedBoundary >= copiesBoundary {
			t.Fatalf("unexpected work boundaries: shared=%d copies=%d", sharedBoundary, copiesBoundary)
		}
		shared, limited := run("a.props", sharedBoundary-1)
		if !limited || shared[1].Fingerprint.Status != "partial" {
			t.Fatalf("work boundary did not qualify incomplete unit: %+v", shared)
		}
	}
}

func TestNuGetProjectUserInputs(t *testing.T) {
	files := map[string]string{
		"App.csproj":            `<Project><ItemGroup><ProjectReference Include="lib/Lib.fsproj"/></ItemGroup></Project>`,
		"lib/Lib.fsproj":        `<Project/>`,
		"lib/Lib.fsproj.user":   `<Project><Import Project="versions.props"/></Project>`,
		"lib/versions.props":    `<Project/>`,
		"other/App.csproj.user": `<Project/>`,
	}
	for _, id := range []string{"nuget:App.csproj", "nuget:lib/Lib.fsproj"} {
		u := adapterUnit(t, files, id)
		if !hasAdapterInput(u, "lib/Lib.fsproj.user") || !hasAdapterInput(u, "lib/versions.props") || hasAdapterInput(u, "other/App.csproj.user") || u.Fingerprint.Status != "complete" {
			t.Errorf("wrong project-specific inputs for %s: %+v", id, u.Inputs)
		}
	}
	files["lib/Lib.fsproj.user"] = `<Project><PropertyGroup><RestoreConfigFile>custom.config</RestoreConfigFile></PropertyGroup></Project>`
	u := adapterUnit(t, files, "nuget:App.csproj")
	if u.Fingerprint.Status != "partial" || u.Fingerprint.Digest != "" {
		t.Errorf("uninspected restore configuration claimed complete")
	}
}

func TestNuGetSDKAndProjectReferenceQualifications(t *testing.T) {
	for _, body := range []string{
		`<Project Sdk="Custom.Corp.Sdk/1.2.3"/>`,
		`<Project Sdk="Microsoft.NET.Sdk/8.0.0"/>`,
		`<Project><Sdk Name="Microsoft.DotNet.Arcade.Sdk" Version="9.0.0"/></Project>`,
		`<Project><ItemGroup><ProjectReference Update="lib.csproj"/></ItemGroup></Project>`,
		`<Project><ItemGroup><ProjectReference Remove="lib.csproj"/></ItemGroup></Project>`,
		`<Project><ItemGroup><ProjectReference/></ItemGroup></Project>`,
	} {
		u := adapterUnit(t, map[string]string{"app.csproj": body}, "nuget:app.csproj")
		if u.Fingerprint.Status != "partial" {
			t.Fatalf("unqualified %s: %+v", body, u)
		}
	}
	u := adapterUnit(t, map[string]string{"app.csproj": `<Project Sdk="Microsoft.NET.Sdk"><Sdk Name="Microsoft.NET.Sdk.Web"/></Project>`}, "nuget:app.csproj")
	if u.Fingerprint.Status != "complete" {
		t.Fatalf("standard SDKs: %+v", u)
	}
}

func TestNuGetPackagesConfigFingerprint(t *testing.T) {
	files := map[string]string{"app.csproj": `<Project/>`, "Packages.Config": `<packages><package id="x" version="1"/></packages>`}
	before := adapterUnit(t, files, "nuget:app.csproj")
	files["Packages.Config"] = `<packages><package id="x" version="2"/></packages>`
	after := adapterUnit(t, files, "nuget:app.csproj")
	if !hasAdapterInput(before, "Packages.Config") || before.Fingerprint.Digest == "" || before.Fingerprint.Digest == after.Fingerprint.Digest {
		t.Fatalf("packages.config not fingerprinted: %+v %+v", before, after)
	}
}

func TestNuGetSharedXMLParsingChargedOnce(t *testing.T) {
	files := map[string]string{"Directory.Build.props": "<Project>" + strings.Repeat("<PropertyGroup><X>y</X></PropertyGroup>", 400) + "</Project>"}
	for i := 0; i < 300; i++ {
		files[fmt.Sprintf("p%03d/a.csproj", i)] = "<Project/>"
	}
	units, _ := Adapters(adapterFiles(files), nil)
	if len(units) != 300 {
		t.Fatalf("got %d units", len(units))
	}
	for _, u := range units {
		if u.Fingerprint.Status != "complete" {
			t.Fatalf("shared XML exhausted work: %+v", u)
		}
	}
}

func TestNuGetProjectSpecificPackagesConfig(t *testing.T) {
	files := map[string]string{
		"App.csproj": `<Project><ItemGroup><ProjectReference Include="Lib.csproj"/></ItemGroup></Project>`,
		"Lib.csproj": `<Project/>`, "Other.csproj": `<Project/>`,
		"packages.config": `<packages/>`, "packages.App.config": `<packages/>`,
		"packages.Lib.config": `<packages/>`, "packages.Other.config": `<packages/>`,
	}
	u := adapterUnit(t, files, "nuget:App.csproj")
	for _, name := range []string{"packages.config", "packages.App.config", "packages.Lib.config"} {
		if !hasAdapterInput(u, name) {
			t.Errorf("missing %s: %+v", name, u)
		}
	}
	if hasAdapterInput(u, "packages.Other.config") {
		t.Fatalf("included unrelated project config: %+v", u)
	}
	before := u.Fingerprint.Digest
	files["packages.Lib.config"] = `<packages><package id="X" version="1"/></packages>`
	if after := adapterUnit(t, files, u.ID); before == "" || before == after.Fingerprint.Digest {
		t.Fatalf("referenced config did not affect fingerprint: %+v", after)
	}
}

func TestNuGetProjectSpecificConfigVariants(t *testing.T) {
	for _, filename := range []string{"packages.My App.config", "packages.My_App.config"} {
		u := adapterUnit(t, map[string]string{"My App.csproj": "<Project/>", filename: "<packages/>"}, "nuget:My App.csproj")
		if u.Fingerprint.Status != "complete" || !hasAdapterInput(u, filename) {
			t.Errorf("%s: %+v", filename, u)
		}
	}
	for _, files := range []map[string]string{
		{"App.csproj": "<Project/>", "packages.app.config": "<packages/>"},
		{"A B.csproj": "<Project/>", "A_B.csproj": "<Project/>", "packages.A_B.config": "<packages/>"},
		{"App.csproj": "<Project/>", "packages.App.config": "<packages/>", "PACKAGES.APP.CONFIG": "<packages/>"},
	} {
		for name := range files {
			if nugetProject(name) {
				if u := adapterUnit(t, files, "nuget:"+name); u.Fingerprint.Status != "partial" {
					t.Errorf("ambiguous config for %s: %+v", name, u)
				}
			}
		}
	}
}
