package dircuemap

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNuGetMissingCentralImport(t *testing.T) {
	for _, ancestor := range []bool{false, true} {
		t.Run(map[bool]string{false: "without_ancestor", true: "with_ancestor"}[ancestor], func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, "sub"), 0700); err != nil {
				t.Fatal(err)
			}
			project := `<Project><Import Project="Directory.Packages.props"/><ItemGroup><PackageReference Include="Example.Core" Version="1.0.0"/></ItemGroup></Project>`
			if err := os.WriteFile(filepath.Join(root, "sub", "A.csproj"), []byte(project), 0600); err != nil {
				t.Fatal(err)
			}
			if ancestor {
				if err := os.WriteFile(filepath.Join(root, "Directory.Packages.props"), []byte(`<Project/>`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			doc, err := Build(t.Context(), root, Options{Source: "directory", ResolutionUnits: true})
			if err != nil {
				t.Fatal(err)
			}
			if doc.ResolutionUnits == nil {
				t.Fatal("missing resolution report")
			}
			found := false
			for _, u := range doc.ResolutionUnits.Units {
				if u.NuGetLinks != nil {
					for _, l := range u.NuGetLinks.Links {
						found = true
						want := ""
						if ancestor {
							want = "Directory.Packages.props"
						}
						if l.CentralPath != want || l.State != "indeterminate" {
							t.Fatalf("%+v", l)
						}
					}
				}
			}
			if !found {
				t.Fatal("missing NuGet link")
			}
		})
	}
}

func TestNuGetImportLimitedWorkStillValidates(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"sub/A.csproj": `<Project><Import Project="Directory.Packages.props"/><ItemGroup><PackageReference Include="Example.Core" Version="1.0.0"/></ItemGroup></Project>`, "Directory.Packages.props": `<Project/>`} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for work := 1; work <= 100; work++ {
		if _, err := Build(t.Context(), root, Options{Source: "directory", ResolutionUnits: true, ResolutionWork: work}); err != nil {
			t.Fatalf("work=%d: %v", work, err)
		}
	}
}
