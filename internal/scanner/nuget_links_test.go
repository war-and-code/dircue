package scanner

import (
	"reflect"
	"testing"
)

func TestNuGetLinksGitDirectoryParity(t *testing.T) {
	props := `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="Example.Core" Version="2.0.0"/></ItemGroup></Project>`
	project := `<Project><ItemGroup><PackageReference Include="example.core"/></ItemGroup></Project>`
	lock := `{"version":2,"dependencies":{"net8.0":{"Example.Core":{"type":"Direct","requested":"[1.0.0, )","resolved":"1.0.0"}},"net9.0":{}}}`
	root, _, _ := gitFixture(t, map[string]string{"Directory.Packages.props": props, "a/A.csproj": project, "b/B.csproj": project, "a/packages.lock.json": lock, "b/packages.lock.json": lock})
	var reports [2]interface{}
	for i, source := range []string{"git", "directory"} {
		r, err := Scan(t.Context(), root, Options{Source: source, ResolutionUnits: true})
		if err != nil {
			t.Fatal(err)
		}
		if r.ResolutionUnits == nil || len(r.ResolutionUnits.Units) != 2 {
			t.Fatalf("%s: %+v", source, r.ResolutionUnits)
		}
		for _, u := range r.ResolutionUnits.Units {
			if u.NuGetLinks == nil || len(u.NuGetLinks.Links) != 2 {
				t.Fatalf("%s: %+v", source, u)
			}
		}
		reports[i] = r.ResolutionUnits.Units
	}
	if !reflect.DeepEqual(reports[0], reports[1]) {
		t.Fatalf("git and directory differ: %+v / %+v", reports[0], reports[1])
	}
}
