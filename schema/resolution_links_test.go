package schema_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/mapdiff"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestSavedPartialInputObservations(t *testing.T) {
	root := t.TempDir()
	const pom = "<project><groupId>org.example</groupId><artifactId>app</artifactId><version>1</version><dependencyManagement><dependencies><dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>2</version></dependency></dependencies></dependencyManagement><dependencies><dependency><groupId>org.example</groupId><artifactId>lib</artifactId></dependency></dependencies></project>"
	const props = `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="Example.Core" Version="2.0.0"/></ItemGroup></Project>`
	const proj = `<Project><ItemGroup><PackageReference Include="example.core" /></ItemGroup></Project>`
	const lock = `{"version":2,"dependencies":{"net8.0":{"example.core":{"type":"Direct","requested":"[1.0.0, )","resolved":"1.0.0"}}}}`
	files := map[string]string{"README.md": "hello", "pom.xml": pom, ".mvn/maven.config": "-Pdev", "Directory.Packages.props": props, "Directory.Build.targets": `<Project><ItemGroup Condition="x"><ProjectReference Include="Extra.csproj"/></ItemGroup></Project>`, "a/App.csproj": proj, "b/Lib.csproj": proj, "a/packages.lock.json": lock, "b/packages.lock.json": lock}
	write := func(p, v string) {
		t.Helper()
		name := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for p, v := range files {
		write(p, v)
	}
	_, schema := compileExportPair(t, "map")
	_, diffSchema := compileExportPair(t, "map-compare")
	build := func() mapdoc.Document {
		t.Helper()
		opts := dircuemap.DefaultOptions()
		opts.Source = "directory"
		opts.NamespacePatterns = []string{"maven:org.example", "nuget:Example.*"}
		doc, err := dircuemap.Build(t.Context(), root, opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(exportJSONValue(t, doc)); err != nil {
			t.Fatal(err)
		}
		data, err := mapdoc.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := mapdoc.UnmarshalStrict(data)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	before := build()
	if before.ResolutionUnits == nil || len(before.ResolutionUnits.Units) != 3 {
		t.Fatalf("inventory %+v", before.ResolutionUnits)
	}
	for _, u := range before.ResolutionUnits.Units {
		if u.NamespaceEvidence == nil || len(u.NamespaceEvidence.Matches) == 0 {
			t.Fatalf("missing namespace for %s: %+v", u.ID, u.NamespaceEvidence)
		}
		if u.Ecosystem == "maven" {
			m := u.MavenManagement
			if m == nil || len(m.Declarations) != 1 || len(m.Declarations[0].Candidates) != 1 || m.Declarations[0].Candidates[0].Version != "2" {
				t.Fatalf("management %+v", m)
			}
		} else if u.NuGetLinks == nil || len(u.NuGetLinks.Links) != 1 || u.NuGetLinks.Links[0].CentralVersion != "2.0.0" || u.NuGetLinks.Links[0].State != "indeterminate" {
			t.Fatalf("links %+v", u.NuGetLinks)
		}
	}
	for _, tc := range []struct {
		file, value string
		count       int
	}{{"README.md", "bye", 0}, {"pom.xml", strings.Replace(pom, ">1<", ">3<", 1), 1}, {"Directory.Packages.props", strings.Replace(props, "2.0.0", "3.0.0", 1), 2}} {
		t.Run(tc.file, func(t *testing.T) {
			write(tc.file, tc.value)
			after := build()
			write(tc.file, files[tc.file])
			diff, err := mapdiff.Compare(before, after)
			if err != nil {
				t.Fatal(err)
			}
			if err := diffSchema.Validate(exportJSONValue(t, diff)); err != nil {
				t.Fatal(err)
			}
			if !diff.ResolutionUnits.Uncertain || len(diff.ResolutionUnits.Units) != 3 {
				t.Fatal(diff.ResolutionUnits)
			}
			n := 0
			for _, u := range diff.ResolutionUnits.Units {
				if u.Status != "unmappable" || u.Reason != "incomplete_inputs" {
					t.Fatalf("unit %+v", u)
				}
				for _, in := range u.Inputs {
					if in.Status != "unmappable" {
						t.Fatal(in)
					}
					if in.ObservedBytes == "different" && in.Path == tc.file {
						n++
					} else if in.ObservedBytes != "equal" {
						t.Fatal(in)
					}
				}
			}
			if n != tc.count {
				t.Fatalf("changed %d, want %d", n, tc.count)
			}
		})
	}
}
