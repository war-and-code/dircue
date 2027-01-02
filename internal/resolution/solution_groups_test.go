package resolution

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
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

func TestMixedSolutionQualifiesManagedUnit(t *testing.T) {
	files := adapterFiles(map[string]string{"App.sln": "Microsoft Visual Studio Solution File, Format Version 12.00\nProject(\"{GUID}\") = \"App\", \"App.csproj\", \"{A}\"\nProject(\"{GUID}\") = \"Native\", \"Native.vcxproj\", \"{B}\"\n", "App.csproj": "<Project/>", "Native.vcxproj": "<Project/>"})
	r := &mapdoc.ResolutionReport{}
	Extend(r, files, nil, AdapterLimits{})
	for _, u := range r.Units {
		if u.ID == "nuget:App.csproj" {
			if u.Coverage.LocalInputs != "partial" || u.Fingerprint.Status != "partial" || u.Fingerprint.Digest != "" || !slices.Contains(u.ReasonCodes, "solution_mixed_project_unmodeled") {
				t.Fatalf("unqualified mixed solution unit: %+v", u)
			}
			return
		}
	}
	t.Fatal("missing managed unit")
}

func TestSolutionGroupMemberCap(t *testing.T) {
	for _, n := range []int{4096, 4097} {
		var sln, xml, filter strings.Builder
		sln.WriteString("Microsoft Visual Studio Solution File, Format Version 12.00\n")
		xml.WriteString("<Solution>")
		filter.WriteString(`{"solution":{"path":"Large.sln","projects":[`)
		for i := 0; i < n; i++ {
			fmt.Fprintf(&sln, "Project(\"{GUID}\") = \"P%d\", \"P%d.csproj\", \"{A%d}\"\n", i, i, i)
			fmt.Fprintf(&xml, `<Project Path="P%d.csproj"/>`, i)
			if i > 0 {
				filter.WriteByte(',')
			}
			fmt.Fprintf(&filter, `"P%d.csproj"`, i)
		}
		xml.WriteString("</Solution>")
		filter.WriteString("]}}")
		groups := buildSolutionGroups(adapterFiles(map[string]string{"Large.sln": sln.String(), "Large.slnx": xml.String(), "Large.slnf": filter.String()}), nil, AdapterLimits{})
		if len(groups) != 3 {
			t.Fatalf("got %d groups", len(groups))
		}
		for _, g := range groups {
			if len(g.Members) != 4096 || g.Status != "partial" || slices.Contains(g.Reasons, "solution_limit") != (n > 4096) {
				t.Errorf("%s with %d entries: %d retained, %s %v", g.Path, n, len(g.Members), g.Status, g.Reasons)
			}
		}
	}
}
