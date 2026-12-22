package resolution

import (
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
	"slices"
	"testing"
)

func TestSolutionGroupsAndMixedProjects(t *testing.T) {
	files := adapterFiles(map[string]string{"App.sln": "Microsoft Visual Studio Solution File, Format Version 12.00\nProject(\"{GUID}\") = \"App\", \"src/App.csproj\", \"{A}\"\nProject(\"{GUID}\") = \"Native\", \"native/Native.vcxproj\", \"{B}\"\n", "src/App.csproj": "<Project Sdk=\"Microsoft.NET.Sdk\"/>", "native/Native.vcxproj": "<Project/>"})
	r := &mapdoc.ResolutionReport{}
	Extend(r, files, nil, AdapterLimits{})
	if len(r.SolutionGroups) != 1 {
		t.Fatal(r.SolutionGroups)
	}
	g := r.SolutionGroups[0]
	if g.Status != "partial" || len(g.Members) != 2 || !slices.Contains(g.Reasons, "mixed_project_unmodeled") {
		t.Fatalf("%+v", g)
	}
	if g.Members[1].Unit != "nuget:src/App.csproj" || g.Members[0].Kind != "mixed" {
		t.Fatalf("%+v", g.Members)
	}
}
func TestSolutionFilter(t *testing.T) {
	files := adapterFiles(map[string]string{"App.slnf": `{"solution":{"path":"App.sln","projects":["src/App.csproj"]}}`, "App.sln": "Microsoft Visual Studio Solution File, Format Version 12.00\nProject(\"{GUID}\") = \"App\", \"src/App.csproj\", \"{A}\"\n", "src/App.csproj": "<Project/>"})
	r := &mapdoc.ResolutionReport{}
	Extend(r, files, nil, AdapterLimits{})
	if len(r.SolutionGroups) != 2 || r.SolutionGroups[1].Base != "App.sln" || len(r.SolutionGroups[1].Members) != 1 {
		t.Fatal(r.SolutionGroups)
	}
}
