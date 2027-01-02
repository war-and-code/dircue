package schema_test

import (
	"encoding/json"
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

func TestSavedLinksRequireConsistentEvidence(t *testing.T) {
	root := t.TempDir()
	for file, body := range map[string]string{
		"pom.xml":                       `<project><groupId>g</groupId><artifactId>p</artifactId><version>1</version><packaging>pom</packaging><dependencyManagement><dependencies><dependency><groupId>g</groupId><artifactId>lib</artifactId><version>2</version></dependency></dependencies></dependencyManagement></project>`,
		"child/pom.xml":                 `<project><parent><groupId>g</groupId><artifactId>p</artifactId><version>1</version></parent><artifactId>child</artifactId><dependencies><dependency><groupId>g</groupId><artifactId>lib</artifactId></dependency></dependencies></project>`,
		"Directory.Packages.props":      `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="Example.Core" Version="2.0.0"/></ItemGroup></Project>`,
		"app/My App.csproj":             `<Project><ItemGroup><PackageReference Include="Example.Core"/></ItemGroup></Project>`,
		"app/packages.My_App.lock.json": `{"version":2,"dependencies":{"net8.0":{"example.core":{"type":"Direct","requested":"[2.0.0, )","resolved":"2.1.0"}}}}`,
	} {
		name := filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opts := dircuemap.Options{Source: "directory", NamespacePatterns: []string{"nuget:Example.*", "maven:g"}}
	doc, err := dircuemap.Build(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	_, schema := compileExportPair(t, "map")
	if err := schema.Validate(exportJSONValue(t, doc)); err != nil {
		t.Fatal(err)
	}
	data, err := mapdoc.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		schemaReject bool
		change       func(*mapdoc.MavenManagementDeclaration, *mapdoc.ResolutionUnit)
	}{
		{"requested disagrees", false, func(_ *mapdoc.MavenManagementDeclaration, n *mapdoc.ResolutionUnit) {
			n.NuGetLinks.Links[0].Requested = "[1.0.0, )"
		}},
		{"resolved is not a request", true, func(_ *mapdoc.MavenManagementDeclaration, n *mapdoc.ResolutionUnit) {
			n.NuGetLinks.Links[0].Requested = ""
		}},
		{"missing retains request", true, func(_ *mapdoc.MavenManagementDeclaration, n *mapdoc.ResolutionUnit) {
			n.NuGetLinks.Links[0].State = "missing"
		}},
		{"central path absent", true, func(_ *mapdoc.MavenManagementDeclaration, n *mapdoc.ResolutionUnit) {
			n.NuGetLinks.Links[0].CentralPath = ""
		}},
		{"central path is project", false, func(_ *mapdoc.MavenManagementDeclaration, n *mapdoc.ResolutionUnit) {
			n.NuGetLinks.Links[0].CentralPath = n.NuGetLinks.Links[0].Project
		}},
		{"two version sources", true, func(_ *mapdoc.MavenManagementDeclaration, n *mapdoc.ResolutionUnit) {
			n.NuGetLinks.Links[0].ReferenceVersion = "2.0.0"
		}},
		{"case folded conflict", false, func(_ *mapdoc.MavenManagementDeclaration, n *mapdoc.ResolutionUnit) {
			x := n.NuGetLinks.Links[0]
			x.PackageID = "EXAMPLE.CORE"
			x.Resolved = "2.2.0"
			n.NuGetLinks.Links = append(n.NuGetLinks.Links, x)
		}},
		{"namespace digest", false, func(_ *mapdoc.MavenManagementDeclaration, n *mapdoc.ResolutionUnit) {
			n.NamespaceEvidence.RulesSHA256 = strings.Repeat("0", 64)
		}},
		{"wrong ecosystem", false, func(_ *mapdoc.MavenManagementDeclaration, n *mapdoc.ResolutionUnit) {
			n.NamespaceEvidence.Matches[0].Kind = "go-require"
		}},
		{"wrong candidate state", true, func(d *mapdoc.MavenManagementDeclaration, _ *mapdoc.ResolutionUnit) {
			d.Candidates[0].State = "effective"
		}},
		{"unqualified candidate", false, func(d *mapdoc.MavenManagementDeclaration, _ *mapdoc.ResolutionUnit) {
			d.Candidates[0].Version = "${revision}"
		}},
		{"explicit version with candidates", true, func(d *mapdoc.MavenManagementDeclaration, _ *mapdoc.ResolutionUnit) { d.Version = "1" }},
		{"broken chain", false, func(d *mapdoc.MavenManagementDeclaration, _ *mapdoc.ResolutionUnit) {
			d.Candidates[0].Chain[0].Evidence = "pom.xml"
		}},
		{"undeclared conflict", false, func(d *mapdoc.MavenManagementDeclaration, _ *mapdoc.ResolutionUnit) {
			d.Candidates = append(d.Candidates, d.Candidates[0])
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved, err := mapdoc.UnmarshalStrict(data)
			if err != nil {
				t.Fatal(err)
			}
			var m *mapdoc.MavenManagementDeclaration
			var n *mapdoc.ResolutionUnit
			for i := range saved.ResolutionUnits.Units {
				u := &saved.ResolutionUnits.Units[i]
				if u.ID == "maven:child/pom.xml" && u.MavenManagement != nil && len(u.MavenManagement.Declarations) == 1 {
					m = &u.MavenManagement.Declarations[0]
				}
				if u.Ecosystem == "nuget" {
					n = u
				}
			}
			if m == nil || len(m.Candidates) != 1 || len(m.Candidates[0].Chain) != 1 || n == nil || n.NuGetLinks == nil || len(n.NuGetLinks.Links) != 1 || n.NuGetLinks.Links[0].State != "match" || len(n.NamespaceEvidence.Matches) == 0 {
				t.Fatalf("unexpected fixture: %v %+v", m, n)
			}
			tc.change(m, n)
			raw, err := json.Marshal(saved)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := mapdoc.UnmarshalStrict(raw); err == nil {
				t.Fatal("strict reader accepted inconsistent observation")
			}
			if tc.schemaReject && schema.Validate(exportJSONValue(t, saved)) == nil {
				t.Fatal("schema accepted inconsistent observation")
			}
		})
	}
}
