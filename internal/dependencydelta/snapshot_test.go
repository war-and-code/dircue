package dependencydelta_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v5"
	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/dependencydelta"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func snapshot(t *testing.T, files map[string]string, workers int) dircuemap.SnapshotReport {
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
	opts.Workers = workers
	r, err := dircuemap.Snapshot(context.Background(), root, dircuemap.SnapshotOptions{Map: opts})
	if err != nil {
		t.Fatal(err)
	}
	bytes, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var saved dircuemap.SnapshotReport
	if err = json.Unmarshal(bytes, &saved); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	return saved
}
func TestSavedSnapshotDeclarationsAcrossEcosystems(t *testing.T) {
	compiled, err := jsonschema.Compile("../../schema/dependency-delta.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, manifest, base, head, key string
		extras                          map[string]string
	}{
		{"npm", "package.json", `{"name":"app","dependencies":{"a":"1"}}`, `{"name":"app","dependencies":{"a":"2"}}`, "a", nil},
		{"pnpm", "package.json", `{"name":"app","packageManager":"pnpm@10","dependencies":{"a":"1"}}`, `{"name":"app","packageManager":"pnpm@10","dependencies":{"a":"2"}}`, "a", map[string]string{"pnpm-lock.yaml": "lockfileVersion: '9.0'\nimporters:\n  .: {}\n"}},
		{"yarn", "package.json", `{"name":"app","packageManager":"yarn@1","dependencies":{"a":"1"}}`, `{"name":"app","packageManager":"yarn@1","dependencies":{"a":"2"}}`, "a", map[string]string{"yarn.lock": "# yarn lockfile v1\n"}},
		{"python", "requirements.txt", "requests==2.31.0\n", "requests==2.32.0\n", "requests", nil},
		{"go", "go.mod", "module example.org/app\ngo 1.26\nrequire example.org/lib v1.0.0\n", "module example.org/app\ngo 1.26\nrequire example.org/lib v1.1.0\n", "example.org/lib", nil},
		{"cargo", "Cargo.toml", "[package]\nname='app'\nversion='0.1.0'\n[dependencies]\nserde='1.0.0'\n", "[package]\nname='app'\nversion='0.1.0'\n[dependencies]\nserde='1.0.1'\n", "serde", nil},
		{"maven", "pom.xml", `<project><modelVersion>4.0.0</modelVersion><groupId>g</groupId><artifactId>app</artifactId><version>1</version><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>1</version></dependency></dependencies></project>`, `<project><modelVersion>4.0.0</modelVersion><groupId>g</groupId><artifactId>app</artifactId><version>1</version><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>2</version></dependency></dependencies></project>`, "g:a:jar", nil},
		{"nuget", "app.csproj", `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup><ItemGroup><PackageReference Include="Pkg" Version="1" /></ItemGroup></Project>`, `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup><ItemGroup><PackageReference Include="Pkg" Version="2" /></ItemGroup></Project>`, "pkg", nil},
		{"gradle", "build.gradle", "dependencies {\n implementation 'g:a:1'\n}\n", "dependencies {\n implementation 'g:a:2'\n}\n", "g:a", map[string]string{"settings.gradle": "rootProject.name = 'app'\n"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{}
			for p, s := range tt.extras {
				files[p] = s
			}
			files[tt.manifest] = tt.base
			a := snapshot(t, files, 1)
			files[tt.manifest] = tt.head
			b := snapshot(t, files, 4)
			if a.Map.ResolutionUnits == nil || b.Map.ResolutionUnits == nil {
				t.Fatal("missing units")
			}
			i := slices.IndexFunc(a.Map.ResolutionUnits.Units, func(u mapdoc.ResolutionUnit) bool { return slices.Contains(u.Members, tt.manifest) })
			if i < 0 {
				t.Fatalf("missing unit: %+v", a.Map.ResolutionUnits)
			}
			old := a.Map.ResolutionUnits.Units[i]
			j := slices.IndexFunc(b.Map.ResolutionUnits.Units, func(u mapdoc.ResolutionUnit) bool { return u.ID == old.ID })
			if j < 0 {
				t.Fatal("missing head unit")
			}
			next := b.Map.ResolutionUnits.Units[j]
			x := dependencydelta.NewIndex(a.Profile.Declarations, a.ManifestFacts)
			y := dependencydelta.NewIndex(b.Profile.Declarations, b.ManifestFacts)
			d := dependencydelta.Compare(&old, &next, x, y, dependencydelta.Limits{})
			t.Logf("coverage=%s signals=%+v reasons=%v", d.Coverage, d.StructuralChanges, d.Reasons)
			encoded, _ := json.Marshal(d)
			var value any
			if err := json.Unmarshal(encoded, &value); err != nil {
				t.Fatal(err)
			}
			if err := compiled.Validate(value); err != nil {
				t.Fatalf("schema: %v", err)
			}
			if len(d.Changed) != 1 || d.Changed[0].HeadValue.Key != tt.key || d.Coverage == "unavailable" {
				t.Fatalf("actual snapshot delta: %+v; declarations: %+v; unit: %+v", d, a.Profile.Declarations, old)
			}
			if tt.name == "maven" && (d.Coverage != "complete" || len(d.StructuralChanges) != 0) {
				t.Fatalf("simple literal Maven bump must have complete direct/structural coverage: %+v; unit %+v", d, old)
			}
			if slices.Contains([]string{"npm", "python", "go", "cargo", "nuget"}, tt.name) && (d.Coverage != "complete" || len(d.StructuralChanges) != 0) {
				t.Fatalf("supported literal bump lost static coverage: %+v", d)
			}
		})
	}
}
func TestSavedProfileContradictionAndChangedCatalog(t *testing.T) {
	pom := `<project><modelVersion>4.0.0</modelVersion><groupId>g</groupId><artifactId>app</artifactId><version>1</version><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>1</version></dependency></dependencies></project>`
	a := snapshot(t, map[string]string{"pom.xml": pom}, 1)
	b := snapshot(t, map[string]string{"pom.xml": pom}, 1)
	for i := range b.Profile.Declarations.Projects {
		for j := range b.Profile.Declarations.Projects[i].Requirements {
			r := &b.Profile.Declarations.Projects[i].Requirements[j]
			if r.Kind == "maven-dependency" {
				r.Value = "g:a:9"
			}
		}
	}
	x := dependencydelta.NewIndex(a.Profile.Declarations, a.ManifestFacts)
	y := dependencydelta.NewIndex(b.Profile.Declarations, b.ManifestFacts)
	d := dependencydelta.Compare(&a.Map.ResolutionUnits.Units[0], &b.Map.ResolutionUnits.Units[0], x, y, dependencydelta.Limits{})
	if d.Coverage != "partial" || len(d.Changed) != 1 || !slices.ContainsFunc(d.StructuralChanges, func(s dependencydelta.Signal) bool { return s.Code == "conflicting_declaration_evidence" }) {
		t.Fatalf("saved contradictory profile unqualified: %+v", d)
	}
	files := map[string]string{"settings.gradle": "rootProject.name='app'\n", "build.gradle": "dependencies { implementation(libs.core) }\n", "gradle/libs.versions.toml": "[libraries]\ncore='g:a:1'\n"}
	a = snapshot(t, files, 1)
	files["gradle/libs.versions.toml"] = "[libraries]\ncore='g:a:2'\n"
	b = snapshot(t, files, 2)
	x = dependencydelta.NewIndex(a.Profile.Declarations, a.ManifestFacts)
	y = dependencydelta.NewIndex(b.Profile.Declarations, b.ManifestFacts)
	d = dependencydelta.Compare(&a.Map.ResolutionUnits.Units[0], &b.Map.ResolutionUnits.Units[0], x, y, dependencydelta.Limits{})
	if slices.ContainsFunc(d.StructuralChanges, func(s dependencydelta.Signal) bool { return s.Code == "conflicting_declaration_evidence" }) {
		t.Fatalf("changed catalog source manufactured contradiction: %+v", d)
	}
	if len(d.Changed) != 1 || d.Changed[0].BaseValue.Version != "1" || d.Changed[0].HeadValue.Version != "2" {
		t.Fatalf("default catalog literal bump missing: %+v", d)
	}
	files["gradle/libs.versions.toml"] = "[versions]\ncore='2'\n[libraries]\ncore={module='g:a',version.ref='core'}\n"
	a = snapshot(t, files, 1)
	files["gradle/libs.versions.toml"] = "[versions]\ncore='3'\n[libraries]\ncore={module='g:a',version.ref='core'}\n"
	b = snapshot(t, files, 2)
	x = dependencydelta.NewIndex(a.Profile.Declarations, a.ManifestFacts)
	y = dependencydelta.NewIndex(b.Profile.Declarations, b.ManifestFacts)
	d = dependencydelta.Compare(&a.Map.ResolutionUnits.Units[0], &b.Map.ResolutionUnits.Units[0], x, y, dependencydelta.Limits{})
	if len(d.Changed) != 1 || d.Changed[0].BaseValue.Version != "2" || d.Changed[0].HeadValue.Version != "3" || slices.ContainsFunc(d.StructuralChanges, func(s dependencydelta.Signal) bool { return s.Code == "conflicting_declaration_evidence" }) {
		t.Fatalf("default catalog module/version.ref bump missing: %+v", d)
	}
}

func TestSavedSnapshotMissingProjectDoesNotInventRemoval(t *testing.T) {
	a := snapshot(t, map[string]string{"package.json": `{"name":"app","dependencies":{"a":"1"}}`}, 1)
	b := snapshot(t, map[string]string{"package.json": `{"name":"app","dependencies":{"a":"1"}}`}, 2)
	b.Profile.Declarations.Projects = nil
	b.Profile.Declarations.Coverage.OmittedFiles = 1
	x := dependencydelta.NewIndex(a.Profile.Declarations, a.ManifestFacts)
	y := dependencydelta.NewIndex(b.Profile.Declarations, b.ManifestFacts)
	d := dependencydelta.Compare(&a.Map.ResolutionUnits.Units[0], &b.Map.ResolutionUnits.Units[0], x, y, dependencydelta.Limits{})
	if len(d.Removed) != 0 || len(d.Added) != 0 || d.Coverage != "partial" {
		t.Fatalf("partially missing saved declarations manufactured absence: %+v", d)
	}
}

func TestSavedLiteralRemovalsWithIndependentCoverageGaps(t *testing.T) {
	for _, tc := range []struct {
		name, manifest, base, head string
		extras                     map[string]string
	}{{"gradle", "build.gradle", "dependencies { implementation 'g:a:1' }", "dependencies {}", map[string]string{"settings.gradle": "rootProject.name='app'\n"}}, {"gradle_catalog", "build.gradle", "dependencies { implementation(libs.core) }", "dependencies {}", map[string]string{"settings.gradle": "rootProject.name='app'\n", "gradle/libs.versions.toml": "[libraries]\ncore='g:a:1'\n"}}, {"pnpm", "package.json", `{"name":"app","packageManager":"pnpm@10","dependencies":{"a":"1"}}`, `{"name":"app","packageManager":"pnpm@10","dependencies":{}}`, map[string]string{"pnpm-lock.yaml": "lockfileVersion: '9.0'\nimporters:\n  .: {}\n"}}, {"yarn", "package.json", `{"name":"app","packageManager":"yarn@1","dependencies":{"a":"1"}}`, `{"name":"app","packageManager":"yarn@1","dependencies":{}}`, map[string]string{"yarn.lock": "# yarn lockfile v1\n"}}} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{}
			for p, s := range tc.extras {
				files[p] = s
			}
			files[tc.manifest] = tc.base
			a := snapshot(t, files, 1)
			files[tc.manifest] = tc.head
			b := snapshot(t, files, 2)
			b.Profile.Declarations.Coverage.OmittedFiles++ // An unrelated omitted manifest must not erase this manifest's proof.
			x := dependencydelta.NewIndex(a.Profile.Declarations, a.ManifestFacts)
			y := dependencydelta.NewIndex(b.Profile.Declarations, b.ManifestFacts)
			old, next := &a.Map.ResolutionUnits.Units[0], &b.Map.ResolutionUnits.Units[0]
			d := dependencydelta.Compare(old, next, x, y, dependencydelta.Limits{})
			if len(d.Removed) != 1 || len(d.Added) != 0 {
				t.Fatalf("supported literal removal lost: %+v; unit %+v; declarations %+v", d, next, b.Profile.Declarations)
			}
		})
	}
}
