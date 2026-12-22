package resolution

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const nugetProps = `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="Example.Core" Version="2.0.0"/></ItemGroup></Project>`
const nugetLock = `{"version":2,"dependencies":{"net8.0":{"example.core":{"type":"Direct","requested":"[1.0.0, )","resolved":"1.0.0"}},"net9.0":{"EXAMPLE.CORE":{"type":"Direct","requested":"[2.0.0, )","resolved":"2.1.0"}},"net10.0":{}}}`

func TestNuGetLinksGroupsAndSharedProps(t *testing.T) {
	files := map[string]string{"Directory.Packages.props": nugetProps, "a/A.csproj": `<Project><ItemGroup><PackageReference Include="Example.Core"/></ItemGroup></Project>`, "b/B.csproj": `<Project><ItemGroup><PackageReference Include="example.core"/></ItemGroup></Project>`, "a/packages.lock.json": nugetLock, "b/packages.lock.json": nugetLock}
	for _, p := range []string{"a/A.csproj", "b/B.csproj"} {
		u := adapterUnit(t, files, "nuget:"+p)
		if u.NuGetLinks == nil || len(u.NuGetLinks.Links) != 3 {
			t.Fatalf("links: %+v", u.NuGetLinks)
		}
		got := map[string]string{}
		for _, l := range u.NuGetLinks.Links {
			got[l.TargetGroup] = l.State
			if l.CentralPath != "Directory.Packages.props" || l.Project != p {
				t.Fatalf("wrong provenance: %+v", l)
			}
			if l.TargetGroup == "net9.0" && l.Resolved != "2.1.0" {
				t.Fatalf("lost resolved: %+v", l)
			}
		}
		if !reflect.DeepEqual(got, map[string]string{"net8.0": "different", "net9.0": "match", "net10.0": "missing"}) {
			t.Fatal(got)
		}
	}
}
func TestNuGetLinksUncertainAndNearest(t *testing.T) {
	for _, tc := range []struct {
		name, ref, props string
		want             string
	}{
		{"conditional", `<PackageReference Include="Example.Core" Condition="x"/>`, nugetProps, "indeterminate"},
		{"override", `<PackageReference Include="Example.Core" VersionOverride="3.0.0"/>`, nugetProps, "indeterminate"},
		{"disabled", `<PackageReference Include="Example.Core" Version="1.0.0"/>`, `<Project><PropertyGroup><ManagePackageVersionsCentrally>false</ManagePackageVersionsCentrally></PropertyGroup></Project>`, "match"},
		{"unsupported", `<PackageReference Include="Example.Core" Version="$(Version)"/>`, `<Project/>`, "indeterminate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"Directory.Packages.props": nugetProps, "a/Directory.Packages.props": tc.props, "a/A.csproj": "<Project><ItemGroup>" + tc.ref + "</ItemGroup></Project>", "a/packages.lock.json": nugetLock}
			u := adapterUnit(t, files, "nuget:a/A.csproj")
			var found bool
			for _, l := range u.NuGetLinks.Links {
				if l.TargetGroup == "net8.0" {
					found = true
					if l.State != tc.want || l.CentralPath != "a/Directory.Packages.props" {
						t.Fatalf("%+v", l)
					}
				}
			}
			if !found {
				t.Fatal(u.NuGetLinks)
			}
		})
	}
}
func BenchmarkNuGetLinksSharedProps(b *testing.B) {
	files := map[string]string{"Directory.Packages.props": nugetProps}
	for i := 0; i < 300; i++ {
		dir := fmt.Sprintf("p%03d", i)
		files[dir+"/App.csproj"] = `<Project><ItemGroup><PackageReference Include="Example.Core"/></ItemGroup></Project>`
		files[dir+"/packages.lock.json"] = nugetLock
	}
	in := adapterFiles(files)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Adapters(in, nil)
	}
}

func TestNuGetLinksRemovedAndBounded(t *testing.T) {
	files := map[string]string{"Directory.Packages.props": nugetProps, "a/A.csproj": `<Project><ItemGroup><PackageReference Include="Example.Core"/></ItemGroup></Project>`, "a/packages.lock.json": nugetLock}
	delete(files, "a/packages.lock.json")
	u := adapterUnit(t, files, "nuget:a/A.csproj")
	if u.NuGetLinks == nil || len(u.NuGetLinks.Links) != 1 || u.NuGetLinks.Links[0].State != "indeterminate" {
		t.Fatalf("removed lock: %+v", u.NuGetLinks)
	}
	files["a/packages.lock.json"] = nugetLock
	delete(files, "Directory.Packages.props")
	u = adapterUnit(t, files, "nuget:a/A.csproj")
	for _, l := range u.NuGetLinks.Links {
		if l.State != "indeterminate" {
			t.Fatalf("removed props: %+v", l)
		}
	}
}
func TestNuGetRequestSubset(t *testing.T) {
	for _, tc := range []struct{ v, r, w string }{{"2.0.0", "[2.0.0, )", "match"}, {"2.0.0", "[1.0.0, )", "different"}, {"2.0", "[2.0.0, )", "indeterminate"}, {"2.0.0", "[2.0.0]", "indeterminate"}, {"2.0.0-preview", "[2.0.0-preview, )", "indeterminate"}, {"02.0.0", "[2.0.0, )", "indeterminate"}} {
		if got := nugetRequestComparison(tc.v, tc.r); got != tc.w {
			t.Fatalf("%q %q = %q", tc.v, tc.r, got)
		}
	}
}

func TestNuGetLinksWorkLimitQualifiesOutput(t *testing.T) {
	files := map[string]string{"Directory.Packages.props": nugetProps, "a/A.csproj": `<Project><ItemGroup><PackageReference Include="Example.Core"/></ItemGroup></Project>`, "a/packages.lock.json": nugetLock}
	units, _, limited := buildAdapters(adapterFiles(files), nil, AdapterLimits{Work: 20})
	if !limited {
		t.Fatal("expected work limit")
	}
	for _, u := range units {
		if u.Fingerprint.Status == "complete" || u.NuGetLinks != nil && u.NuGetLinks.Status == "complete" {
			t.Fatalf("limited input advertised complete: %+v", u)
		}
	}
}

func TestNuGetLinksIncompleteInventoryQualifiesOwnership(t *testing.T) {
	files := map[string]string{"Directory.Packages.props": nugetProps, "a/A.csproj": `<Project><ItemGroup><PackageReference Include="Example.Core"/></ItemGroup></Project>`, "a/packages.lock.json": nugetLock}
	units, _, _ := buildAdapters(adapterFiles(files), nil, AdapterLimits{SourceIncomplete: true})
	if len(units) != 1 || units[0].NuGetLinks == nil || units[0].NuGetLinks.Status != "partial" {
		t.Fatalf("%+v", units)
	}
	for _, l := range units[0].NuGetLinks.Links {
		if l.State != "indeterminate" || l.Reason != "inventory_incomplete" {
			t.Fatalf("%+v", l)
		}
	}
}

func TestNuGetLinksTargetReportingLimit(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"version":2,"dependencies":{`)
	for i := 0; i <= nugetLinkLimit; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"net%d":{}`, i)
	}
	b.WriteString(`}}`)
	files := map[string]string{"Directory.Packages.props": nugetProps, "a/A.csproj": `<Project><ItemGroup><PackageReference Include="Example.Core"/></ItemGroup></Project>`, "a/packages.lock.json": b.String()}
	u := adapterUnit(t, files, "nuget:a/A.csproj")
	if u.NuGetLinks == nil || u.NuGetLinks.Status != "partial" || len(u.NuGetLinks.Links) != 1 || u.NuGetLinks.Links[0].State != "indeterminate" {
		t.Fatalf("limit not qualified: %+v", u.NuGetLinks)
	}
}

func TestNuGetLockBoundAndMalformedGroups(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"version":2,"dependencies":{"net8.0":{`)
	for i := 0; i < nugetLinkLimit; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"Pkg%d":{"type":"Direct","requested":"[1.0.0, )","resolved":"1.0.0"}`, i)
	}
	b.WriteString(`,"Transitive":{"type":"Transitive"}}}}`)
	o := readNuGetLock([]byte(b.String()), "")
	if !o.valid || len(o.entries) != nugetLinkLimit {
		t.Fatalf("direct limit: valid=%v entries=%d", o.valid, len(o.entries))
	}
	for _, s := range []string{`{"version":2,"dependencies":{"":{}}}`, `{"version":2,"dependencies":{"net8.0":null}}`} {
		if readNuGetLock([]byte(s), "").valid {
			t.Fatalf("accepted %s", s)
		}
	}
}

func TestNuGetLinksDoNotCertifyConflictingDeclarations(t *testing.T) {
	for _, body := range []string{
		`<ItemGroup><PackageReference Include="Example.Core" Version="1.0.0"/><PackageReference Include="example.core" Version="2.0.0"/></ItemGroup>`,
		`<ItemGroup><PackageReference Include="Example.Core"><Other><Version>1.0.0</Version></Other></PackageReference></ItemGroup>`,
		`<ItemGroup><PackageReference Include="Example.Core" VersionOverride=""><Version>1.0.0</Version></PackageReference></ItemGroup>`,
	} {
		u := adapterUnit(t, map[string]string{"A.csproj": "<Project>" + body + "</Project>", "packages.lock.json": nugetLock}, "nuget:A.csproj")
		if u.NuGetLinks == nil || len(u.NuGetLinks.Links) == 0 {
			t.Fatal(body)
		}
		for _, link := range u.NuGetLinks.Links {
			if link.State != "indeterminate" {
				t.Fatalf("unqualified link %+v", link)
			}
		}
	}
}
