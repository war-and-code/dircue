package reconcilerules_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/reconcilerules"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
	"github.com/war-and-code/dircue/v2/schema"
)

func saved(t *testing.T, files map[string]string) (*dircuemap.SnapshotReport, *dircuemap.SnapshotReport) {
	t.Helper()
	root := t.TempDir()
	for p, s := range files {
		p = filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opts := dircuemap.DefaultOptions()
	opts.Source = "directory"
	opts.ResolutionUnits = true
	live, err := dircuemap.Snapshot(t.Context(), root, dircuemap.SnapshotOptions{Map: opts})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(live)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := dircuemap.ReadSnapshot(data)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	return &live, snap
}
func unit(t *testing.T, s *dircuemap.SnapshotReport, member string) *mapdoc.ResolutionUnit {
	t.Helper()
	if s.Map.ResolutionUnits != nil {
		for i := range s.Map.ResolutionUnits.Units {
			u := &s.Map.ResolutionUnits.Units[i]
			if slices.Contains(u.Members, member) {
				return u
			}
		}
	}
	t.Fatalf("missing unit for %s: %+v", member, s.Map.ResolutionUnits)
	return nil
}
func records(t *testing.T, s *dircuemap.SnapshotReport, member string) []reconcilerules.Direct {
	t.Helper()
	work := 100000
	d, reasons := reconcilerules.New(s.Profile.Declarations, s.ManifestFacts, s.Map.ResolutionUnits.Units).ForUnit(unit(t, s, member), &work)
	if len(reasons) > 0 {
		t.Logf("qualifications: %v", reasons)
	}
	return d
}
func one(t *testing.T, rows []reconcilerules.Direct) reconcilerules.Direct {
	t.Helper()
	if len(rows) != 1 {
		t.Fatalf("want one declaration: %+v", rows)
	}
	return rows[0]
}

func TestActualSavedSnapshotsAcrossEcosystems(t *testing.T) {
	for _, tc := range []struct {
		name, member, key, version, scope string
		files                             map[string]string
	}{
		{"maven", "pom.xml", "g:lib", "1.2.3", "runtime", map[string]string{"pom.xml": `<project><groupId>g</groupId><artifactId>app</artifactId><version>1</version><dependencies><dependency><groupId>g</groupId><artifactId>lib</artifactId><version>1.2.3</version></dependency></dependencies></project>`}},
		{"nuget", "App.csproj", "example.lib", "1.2.3", "all", map[string]string{"App.csproj": `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="Example.Lib" Version="1.2.3" /></ItemGroup></Project>`}},
		{"npm", "package.json", "@org/lib", "1.2.3", "runtime", map[string]string{"package.json": `{"name":"app","dependencies":{"@org/lib":"1.2.3"}}`}},
		{"pnpm", "package.json", "@org/lib", "1.2.3", "runtime", map[string]string{"package.json": `{"name":"app","packageManager":"pnpm@10.0.0","dependencies":{"@org/lib":"1.2.3"}}`, "pnpm-lock.yaml": "lockfileVersion: '9.0'\nimporters:\n  .: {}\n"}},
		{"yarn", "package.json", "@org/lib", "1.2.3", "runtime", map[string]string{"package.json": `{"name":"app","packageManager":"yarn@1.22.0","dependencies":{"@org/lib":"1.2.3"}}`, "yarn.lock": "# yarn lockfile v1\n"}},
		{"go", "go.mod", "example.org/lib/v2", "v2.3.4", "all", map[string]string{"go.mod": "module example.org/app\ngo 1.26\nrequire example.org/lib/v2 v2.3.4\n"}},
		{"python", "requirements.txt", "some-pkg", "1.2.3", "runtime", map[string]string{"requirements.txt": "Some_Pkg==1.2.3\n"}},
		{"cargo", "Cargo.toml", "real-crate", "1.2.3", "runtime", map[string]string{"Cargo.toml": "[package]\nname='app'\nversion='1.0.0'\n[dependencies]\nalias={package='real-crate',version='=1.2.3'}\n"}},
		{"gradle", "build.gradle.kts", "g:lib", "1.2.3", "runtime", map[string]string{"settings.gradle.kts": "rootProject.name = \"app\"\n", "build.gradle.kts": "dependencies { implementation(libs.core) }\n", "gradle/libs.versions.toml": "[versions]\ncore='1.2.3'\n[libraries]\ncore={module='g:lib',version.ref='core'}\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live, s := saved(t, tc.files)
			a, b := records(t, live, tc.member), records(t, s, tc.member)
			if !reflect.DeepEqual(a, b) {
				t.Fatalf("live/saved mismatch: %+v / %+v", a, b)
			}
			d := one(t, b)
			if d.Key != tc.key || d.Version != tc.version || d.Reason != "" || d.Qualify(tc.scope, "", "") != "" {
				t.Fatalf("unsupported literal: %+v qualification=%s", d, d.Qualify(tc.scope, "", ""))
			}
			if d.RuleSet != tc.name+"-direct-package-comparison-v1" {
				t.Fatal(d.RuleSet)
			}
			checkReconcileAPI(t, live, s, d, tc.scope)
		})
	}
}

func TestNoLockCentralVersionsAndTargets(t *testing.T) {
	files := map[string]string{"Directory.Packages.props": `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="Example.Core" Version="2.0.0"/></ItemGroup></Project>`, "A/App.csproj": `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFrameworks>net8.0;net9.0</TargetFrameworks><RuntimeIdentifiers>linux-x64;win-x64</RuntimeIdentifiers></PropertyGroup><ItemGroup><PackageReference Include="Example.Core"/></ItemGroup></Project>`, "B/Lib.csproj": `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup><ItemGroup><PackageReference Include="example.core"/></ItemGroup></Project>`}
	_, s := saved(t, files)
	for _, member := range []string{"A/App.csproj", "B/Lib.csproj"} {
		d := one(t, records(t, s, member))
		if d.Reason != "" || d.Version != "2.0.0" || d.VersionSource != "Directory.Packages.props" {
			t.Fatalf("no-lock CPM: %+v; links %+v", d, unit(t, s, member).NuGetLinks)
		}
		if d.Qualify("all", "net8.0", map[bool]string{true: "linux-x64", false: ""}[member == "A/App.csproj"]) != "" {
			t.Fatalf("target rejected %+v", d)
		}
		if d.Qualify("all", "net7.0", "") == "" {
			t.Fatal("other framework accepted")
		}
		if d.Qualify("all", "", "") == "" {
			t.Fatal("omitted framework accepted")
		}
	}
}

func TestNugetUnsupportedSavedSemantics(t *testing.T) {
	for name, body := range map[string]string{
		"private_attribute": `<ItemGroup><PackageReference Include="A" Version="1.0.0" PrivateAssets="all"/></ItemGroup>`,
		"private_child":     `<ItemGroup><PackageReference Include="A" Version="1.0.0"><PrivateAssets>all</PrivateAssets></PackageReference></ItemGroup>`,
		"conditional":       `<ItemGroup Condition="'$(TargetFramework)' == 'net8.0'"><PackageReference Include="A" Version="1.0.0"/></ItemGroup>`,
		"range":             `<ItemGroup><PackageReference Include="A" Version="[1.0.0,2.0.0)"/></ItemGroup>`,
		"floating":          `<ItemGroup><PackageReference Include="A" Version="1.*"/></ItemGroup>`,
		"override":          `<ItemGroup><PackageReference Include="A" VersionOverride="1.0.0"/></ItemGroup>`,
		"target_edit":       `<ItemGroup><PackageReference Include="A" Version="1.0.0"/></ItemGroup><Target Name="Edit"><ItemGroup><PackageReference Remove="A"/></ItemGroup></Target>`,
	} {
		t.Run(name, func(t *testing.T) {
			_, s := saved(t, map[string]string{"App.csproj": `<Project Sdk="Microsoft.NET.Sdk">` + body + `</Project>`})
			d := one(t, records(t, s, "App.csproj"))
			if d.Reason == "" || d.Qualify("all", "net8.0", "") == "" {
				t.Fatalf("unsafe literal interpretation: %+v", d)
			}
		})
	}
}

func TestNugetCPMDoesNotEraseConditionalOrPrivateMetadata(t *testing.T) {
	for _, attr := range []string{`Condition="'$(TargetFramework)' == 'net8.0'"`, `PrivateAssets="all"`} {
		_, s := saved(t, map[string]string{"Directory.Packages.props": `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="A" Version="1.0.0"/></ItemGroup></Project>`, "App.csproj": `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="A" ` + attr + `/></ItemGroup></Project>`})
		d := one(t, records(t, s, "App.csproj"))
		if d.Reason == "" {
			t.Fatalf("CPM erased uncertainty %+v", d)
		}
	}
}

func TestQualifiedFormsAndScopes(t *testing.T) {
	for _, tc := range []struct {
		member, text string
		extras       map[string]string
	}{
		{"package.json", `{"name":"app","dependencies":{"a":"^1.0.0"}}`, nil},
		{"go.mod", "module example.org/app\ngo 1.26\nrequire example.org/lib v1.0.0\nreplace example.org/lib => example.org/fork v1.0.0\n", nil},
		{"requirements.txt", "a==1.0.0; python_version >= '3.8'\n", nil},
		{"Cargo.toml", "[package]\nname='app'\nversion='1.0.0'\n[target.'cfg(unix)'.dependencies]\na='=1.0.0'\n", nil},
		{"Cargo.toml", "[package]\nname='app'\nversion='1.0.0'\n[dependencies]\na='1.0.0'\n", nil},
		{"build.gradle", "dependencies { implementation 'g:a:1.+' }\n", map[string]string{"settings.gradle": "rootProject.name='app'\n"}},
	} {
		t.Run(tc.member+tc.text, func(t *testing.T) {
			files := map[string]string{tc.member: tc.text}
			for p, s := range tc.extras {
				files[p] = s
			}
			live, s := saved(t, files)
			d := one(t, records(t, s, tc.member))
			if d.Reason == "" {
				t.Fatalf("unqualified dynamic semantics: %+v", d)
			}
			checkReconcileAPI(t, live, s, d, "all")
		})
	}
	_, s := saved(t, map[string]string{"package.json": `{"name":"app","devDependencies":{"a":"1.0.0"}}`})
	d := one(t, records(t, s, "package.json"))
	if d.Qualify("runtime", "", "") == "" || d.Qualify("test", "", "") != "" {
		t.Fatalf("lost section scope: %+v", d)
	}
	_, s = saved(t, map[string]string{"settings.gradle": "rootProject.name='app'\n", "build.gradle": "dependencies { testImplementation 'g:a:1.0.0' }\n"})
	d = one(t, records(t, s, "build.gradle"))
	if d.Qualify("runtime", "", "") == "" || d.Qualify("test", "", "") != "" {
		t.Fatalf("lost configuration: %+v", d)
	}
}

func TestLegacyCollisionAndWorkLimit(t *testing.T) {
	_, s := saved(t, map[string]string{"App.csproj": `<Project Sdk="Microsoft.NET.Sdk"/>`, "packages.config": `<packages><package id="Old" version="1.0.0" targetFramework="net48"/></packages>`})
	d := one(t, records(t, s, "App.csproj"))
	if d.Member != "App.csproj" || d.Reason != "legacy_packages_config_directness_unknown" {
		t.Fatalf("legacy directness asserted: %+v", d)
	}
	_, s = saved(t, map[string]string{"App.csproj": `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="A" Version="1.0.0"/><PackageReference Include="a" Version="2.0.0"/></ItemGroup></Project>`})
	rows := records(t, s, "App.csproj")
	if len(rows) != 2 || !slices.ContainsFunc(rows, func(d reconcilerules.Direct) bool { return d.Reason == "duplicate_or_colliding_declarations" }) {
		t.Fatalf("collision coalesced %+v", rows)
	}
	work := 1
	rows, reasons := reconcilerules.New(s.Profile.Declarations, s.ManifestFacts, s.Map.ResolutionUnits.Units).ForUnit(unit(t, s, "App.csproj"), &work)
	if work < 0 || len(rows) > 0 || !slices.Contains(reasons, "declaration_work_limit") {
		t.Fatalf("limit hidden rows=%+v reasons=%v work=%d", rows, reasons, work)
	}
	// Reverse the retained input collections, including profile declarations.
	before := records(t, s, "App.csproj")
	slices.Reverse(s.Profile.Declarations.Projects)
	for i := range s.Profile.Declarations.Projects {
		slices.Reverse(s.Profile.Declarations.Projects[i].Requirements)
	}
	slices.Reverse(s.ManifestFacts.Files)
	if after := records(t, s, "App.csproj"); !reflect.DeepEqual(before, after) {
		t.Fatalf("order affected evidence %+v / %+v", before, after)
	}
}

func TestUnassignedLegacyPackagesRemainExplicit(t *testing.T) {
	_, s := saved(t, map[string]string{"packages.config": `<packages><package id="A" version="1.0.0"/></packages>`})
	if !slices.ContainsFunc(s.Profile.Declarations.Projects, func(p declarations.Project) bool { return strings.EqualFold(p.ID, "packages.config") }) {
		t.Fatal("legacy declarations missing from profile")
	}
	// Standalone legacy files have no restore project identity. The caller can
	// surface this unsupported directness from retained profile evidence.
	if s.Map.ResolutionUnits != nil && len(s.Map.ResolutionUnits.Units) != 0 {
		t.Fatalf("invented project restore unit %+v", s.Map.ResolutionUnits)
	}
}

func digest(data []byte) string { s := sha256.Sum256(data); return hex.EncodeToString(s[:]) }
func checkReconcileAPI(t *testing.T, live, s *dircuemap.SnapshotReport, d reconcilerules.Direct, scope string) {
	t.Helper()
	key, name := d.Key, d.Coordinate
	if d.Ecosystem == "maven" {
		key = strings.ReplaceAll(key, ":", "/")
		_, name, _ = strings.Cut(d.Coordinate, ":")
	} else if d.Ecosystem == "golang" {
		name = path.Base(d.Key)
	}
	components := []any{map[string]any{"type": "library", "name": name, "version": d.Version, "bom-ref": "lib", "purl": "pkg:" + d.Ecosystem + "/" + key + map[bool]string{true: "@" + d.Version, false: ""}[d.Version != ""]}}
	report := func(present bool) []byte {
		cs := []any{}
		deps := []string{}
		if present {
			cs = components
			deps = []string{"lib"}
		}
		edges := []any{map[string]any{"ref": "root", "dependsOn": deps}}
		if present {
			edges = append(edges, map[string]any{"ref": "lib", "dependsOn": []string{}})
		}
		data, err := json.Marshal(map[string]any{"bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1, "components": cs, "metadata": map[string]any{"component": map[string]any{"type": "application", "name": "app", "bom-ref": "root"}}, "dependencies": edges})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	match, missing := report(true), report(false)
	attachments := []dircuemap.ReportAttachment{{Kind: "cyclonedx-json", Data: match}, {Kind: "cyclonedx-json", Data: missing}}
	run := func(snapshot *dircuemap.SnapshotReport, verified bool, reverse bool) *dircuemap.Reconciliation {
		raw, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		bindings := []dircuemap.ReportBinding{}
		for _, a := range attachments {
			b := dircuemap.ReportBinding{ReportSHA256: digest(a.Data), MemberID: d.Member, Scope: scope, Coverage: "complete"}
			if verified {
				b.SnapshotSHA256 = digest(raw)
			}
			bindings = append(bindings, b)
		}
		as := slices.Clone(attachments)
		if reverse {
			slices.Reverse(as)
			slices.Reverse(bindings)
		}
		result, err := dircuemap.Reconcile(raw, as, dircuemap.ReconcileOptions{Bindings: bindings})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		var value any
		if err = json.Unmarshal(data, &value); err != nil {
			t.Fatal(err)
		}
		if err = schema.ValidateReconciliation(value); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{digest(match): "supported_match", digest(missing): "missing_from_report"}
		for _, r := range result.Reports {
			if len(r.Comparisons) != 1 {
				t.Fatalf("missing comparison: %+v", r)
			}
			row := r.Comparisons[0]
			expected := want[r.SHA256]
			if !verified || d.Reason != "" && (d.Reason != "unresolved_declaration_version" || r.SHA256 != digest(missing)) {
				expected = "indeterminate"
			}
			if row.Status != expected {
				t.Fatalf("API %s/%s got %+v; report=%+v snapshot unit=%+v", d.RuleSet, expected, row, r, unit(t, s, d.Member))
			}
			if verified && d.Reason == "" && r.SHA256 == digest(match) && row.DirectEdge != "direct" {
				t.Fatalf("direct edge not retained %+v", row)
			}
		}
		return result
	}
	baseline := run(s, true, false)
	if got := run(s, true, true); !reflect.DeepEqual(baseline, got) {
		t.Fatal("reversing attachments/bindings changed result")
	}
	if got := run(live, true, false); !reflect.DeepEqual(baseline, got) {
		t.Fatal("live/saved reconciliation mismatch")
	}
	run(s, false, false)
}

func TestNugetTargetContextBoundsAndRuntimeScope(t *testing.T) {
	var frameworks []string
	for i := 0; i < 1025; i++ {
		frameworks = append(frameworks, fmt.Sprintf("net%d", i))
	}
	for name, frameworks := range map[string]string{"many": strings.Join(frameworks, ";"), "long": strings.Repeat("x", 129)} {
		t.Run(name, func(t *testing.T) {
			_, s := saved(t, map[string]string{"App.csproj": `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFrameworks>` + frameworks + `</TargetFrameworks></PropertyGroup><ItemGroup><PackageReference Include="A" Version="1.0.0"/></ItemGroup></Project>`})
			d := one(t, records(t, s, "App.csproj"))
			if d.Reason == "" || len(d.Frameworks) > 1024 || slices.ContainsFunc(d.Frameworks, func(s string) bool { return len(s) > 128 }) {
				t.Fatalf("target context escaped bounds: %+v", d)
			}
		})
	}
	_, s := saved(t, map[string]string{"App.csproj": `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="A" Version="1.0.0"/></ItemGroup></Project>`})
	d := one(t, records(t, s, "App.csproj"))
	if d.Qualify("runtime", "", "") == "" || d.Qualify("all", "", "") != "" {
		t.Fatalf("runtime inventory cannot establish all PackageReference absence: %+v", d)
	}
}

func TestGradleRetainedValueBounds(t *testing.T) {
	_, s := saved(t, map[string]string{"settings.gradle": "rootProject.name='app'\n", "build.gradle": "dependencies { implementation 'g:a:" + strings.Repeat("1", 4097) + "' }\n"})
	rows := records(t, s, "build.gradle")
	for _, d := range rows {
		if d.Reason == "" || len(d.Key) > 4096 || len(d.Coordinate) > 4096 || len(d.Version) > 4096 || len(d.Scope) > 4096 || len(d.VersionSource) > 4096 {
			t.Fatalf("unbounded declaration output: key=%d coordinate=%d version=%d scope=%d source=%d reason=%s", len(d.Key), len(d.Coordinate), len(d.Version), len(d.Scope), len(d.VersionSource), d.Reason)
		}
	}
}

func TestVersionComparisonsDoNotInferResolvedVersions(t *testing.T) {
	for _, tc := range []struct{ ecosystem, declared, observed, want string }{
		{"nuget", "1.2.3", "1.2.3", "equal"},
		{"nuget", "1.2.3", "1.2.4", "indeterminate"},
		{"golang", "v1.2.3", "v1.3.0", "indeterminate"},
		{"golang", "v1.2.3+incompatible", "v1.2.3", "indeterminate"},
		{"golang", "v1.2", "v1.2.0", "indeterminate"},
		{"pypi", "1.0", "1.0.0", "equal"},
		{"pypi", "1.0", "1.1.0", "different"},
		{"pypi", "1.0rc1", "1.0.0rc1", "indeterminate"},
		{"npm", "1.0.0", "2.0.0", "different"},
	} {
		d := reconcilerules.Direct{Ecosystem: tc.ecosystem, Version: tc.declared}
		if got := d.CompareVersion(tc.observed); got != tc.want {
			t.Errorf("%s %s/%s: got %s want %s", tc.ecosystem, tc.declared, tc.observed, got, tc.want)
		}
	}
}

func TestNugetContradictoryLinkCannotCertifyDeclaration(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
	}{
		{"reference", map[string]string{"App.csproj": `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="A" Version="1.0.0"/></ItemGroup></Project>`}},
		{"central", map[string]string{"Directory.Packages.props": `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="A" Version="1.0.0"/></ItemGroup></Project>`, "App.csproj": `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="A"/></ItemGroup></Project>`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, s := saved(t, tc.files)
			u := unit(t, s, "App.csproj")
			if len(u.NuGetLinks.Links) != 1 {
				t.Fatal(u.NuGetLinks)
			}
			u.NuGetLinks.Links[0].ReferenceVersion = "2.0.0"
			d := one(t, records(t, s, "App.csproj"))
			if d.Reason == "" {
				t.Fatalf("contradictory link accepted: %+v", d)
			}
		})
	}
}

func TestIncompatibleDeclarationsAndInvalidPinsAreQualified(t *testing.T) {
	_, s := saved(t, map[string]string{"package.json": `{"name":"app","dependencies":{"a":"1.0.0"}}`})
	for i := range s.Profile.Declarations.Projects {
		p := &s.Profile.Declarations.Projects[i]
		if p.ID == "package.json" {
			p.Requirements = append(p.Requirements, declarations.Requirement{Kind: "maven-dependency", Value: "g:a:1.0.0", State: "declared"})
		}
	}
	work := 100000
	rows, reasons := reconcilerules.New(s.Profile.Declarations, s.ManifestFacts, s.Map.ResolutionUnits.Units).ForUnit(unit(t, s, "package.json"), &work)
	if len(rows) != 1 || rows[0].Ecosystem != "npm" || !slices.Contains(reasons, "incompatible_declaration_ecosystem") {
		t.Fatalf("misplaced declaration: %+v %+v", rows, reasons)
	}
	for _, tc := range []struct{ member, body string }{
		{"package.json", `{"name":"app","dependencies":{"a":"01.2.3"}}`},
		{"Cargo.toml", "[package]\nname='app'\nversion='1.0.0'\n[dependencies]\na='=01.2.3'\n"},
	} {
		t.Run(tc.member, func(t *testing.T) {
			_, snap := saved(t, map[string]string{tc.member: tc.body})
			d := one(t, records(t, snap, tc.member))
			if d.Reason == "" {
				t.Fatalf("invalid version accepted: %+v", d)
			}
		})
	}
}

func TestGoModuleMajorMismatchInSavedDeclaration(t *testing.T) {
	_, s := saved(t, map[string]string{"go.mod": "module example.org/app\ngo 1.26\nrequire example.org/lib v1.2.3\n"})
	if before := one(t, records(t, s, "go.mod")); before.Reason != "" {
		t.Fatal(before)
	}
	for _, p := range s.Profile.Declarations.Projects {
		for i, ref := range p.References {
			if ref.Kind == "go-require" {
				p.References[i].Value = "example.org/lib@v2.1.0"
			}
		}
	}
	if d := one(t, records(t, s, "go.mod")); d.Reason != "unresolved_declaration_version" {
		t.Fatalf("mismatched major accepted: %+v", d)
	}
}

func TestUnsupportedCargoScopeCannotEstablishComparison(t *testing.T) {
	_, s := saved(t, map[string]string{"Cargo.toml": "[package]\nname='app'\nversion='1.0.0'\n[dependencies]\na='=1.0.0'\n"})
	for i := range s.Profile.Declarations.Projects {
		for j := range s.Profile.Declarations.Projects[i].Requirements {
			r := &s.Profile.Declarations.Projects[i].Requirements[j]
			if r.Kind == "cargo-dependency" {
				r.Condition = ""
			}
		}
	}
	d := one(t, records(t, s, "Cargo.toml"))
	if d.Reason == "" || d.Qualify("all", "", "") == "" {
		t.Fatalf("unknown scope accepted: %+v", d)
	}
}
