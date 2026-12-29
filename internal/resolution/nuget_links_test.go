package resolution

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
)

const nugetProps = `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="Example.Core" Version="2.0.0"/></ItemGroup></Project>`
const nugetLock = `{"version":2,"dependencies":{"net8.0":{"example.core":{"type":"Direct","requested":"[1.0.0, )","resolved":"1.0.0"}},"net9.0":{"EXAMPLE.CORE":{"type":"Direct","requested":"[2.0.0, )","resolved":"2.1.0"}},"net10.0":{}}}`

func TestNuGetLinksGroupsAndSharedProps(t *testing.T) {
	files := map[string]string{
		"Directory.Packages.props": nugetProps,
		"a/A.csproj":               `<Project><ItemGroup><PackageReference Include="Example.Core"/></ItemGroup></Project>`,
		"b/B.csproj":               `<Project><ItemGroup><PackageReference Include="example.core"/></ItemGroup></Project>`,
		"a/packages.lock.json":     strings.Replace(nugetLock, `"version":2`, `"version":1`, 1),
		"b/packages.lock.json":     nugetLock,
	}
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
	for _, tc := range []struct{ v, r, w string }{{"2.0.0", "[2.0.0, )", "match"}, {"2.0.0", "[1.0.0, )", "different"}, {"2.0", "[2.0.0, )", "indeterminate"}, {"2.0.0", "[2.0.0]", "indeterminate"}, {"2.0.0-preview", "[2.0.0-preview, )", "indeterminate"}, {"02.0.0", "[2.0.0, )", "indeterminate"}, {"2147483648.0.1", "[2147483648.0.1, )", "indeterminate"}, {"1.0.0", "[2147483648.0.1, )", "indeterminate"}} {
		if got := resolutionrules.NuGetRequestComparison(tc.v, tc.r); got != tc.w {
			t.Fatalf("%q %q = %q", tc.v, tc.r, got)
		}
	}
}

func TestNuGetLinksWorkLimitQualifiesOutput(t *testing.T) {
	files := map[string]string{"Directory.Packages.props": nugetProps, "a/A.csproj": `<Project><ItemGroup><PackageReference Include="Example.Core"/></ItemGroup></Project>`, "a/packages.lock.json": nugetLock}
	var groups strings.Builder
	groups.WriteString(`{"version":2,"dependencies":{`)
	for i := 0; i < 30; i++ {
		if i > 0 {
			groups.WriteByte(',')
		}
		fmt.Fprintf(&groups, `"net%d":{}`, i)
	}
	groups.WriteString(`}}`)
	files["a/packages.lock.json"] = groups.String()
	units, _, limited := buildAdapters(adapterFiles(files), nil, AdapterLimits{Work: 20})
	if limited {
		t.Fatal("optional links consumed the adapter inventory budget")
	}
	for _, u := range units {
		if u.Fingerprint.Status != "complete" || u.NuGetLinks == nil || u.NuGetLinks.Status != "partial" {
			t.Fatalf("unexpected inventory or link status: %+v", u)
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

func TestNuGetLinksCompetingLockRedirect(t *testing.T) {
	files := map[string]string{"a/A.csproj": `<Project><ItemGroup><PackageReference Include="Example.Core" Version="1.0.0"/></ItemGroup></Project>`, "a/packages.lock.json": nugetLock, "b/B.csproj": `<Project><PropertyGroup><NuGetLockFilePath>../a/packages.lock.json</NuGetLockFilePath></PropertyGroup></Project>`}
	u := adapterUnit(t, files, "nuget:a/A.csproj")
	for _, l := range u.NuGetLinks.Links {
		if l.State != "indeterminate" {
			t.Fatalf("contested lock: %+v", l)
		}
	}
}

func TestNuGetLockRejectsInvalidValues(t *testing.T) {
	for _, s := range []string{
		`{"version":2,"dependencies":{"net8.0":{"Example.Core":null}}}`,
		`{"version":2,"dependencies":{"net\u00008.0":{}}}`,
		`{"version":2,"dependencies":{"net8.0":{"Example.Core":{"type":"Direct","requested":"[1.0.0, )","resolved":"1.0.0\u0000"}}}}`,
	} {
		if readNuGetLock([]byte(s), "").valid {
			t.Fatalf("accepted %s", s)
		}
	}
}

func TestNuGetLinksScopedRedirects(t *testing.T) {
	for _, redirect := range []struct {
		name, body string
		uncertain  bool
	}{
		{"unrelated", `<Project><PropertyGroup><NuGetLockFilePath>../other/packages.lock.json</NuGetLockFilePath></PropertyGroup></Project>`, false},
		{"computed", `<Project><PropertyGroup><NuGetLockFilePath>$(LockPath)</NuGetLockFilePath></PropertyGroup></Project>`, true},
		{"import", `<Project><Import Project="other.props"/></Project>`, false},
	} {
		t.Run(redirect.name, func(t *testing.T) {
			files := map[string]string{"a/A.csproj": `<Project><ItemGroup><PackageReference Include="Example.Core" Version="1.0.0"/></ItemGroup></Project>`, "a/packages.lock.json": nugetLock, "b/B.csproj": redirect.body}
			u := adapterUnit(t, files, "nuget:a/A.csproj")
			for _, l := range u.NuGetLinks.Links {
				if l.TargetGroup == "net8.0" && (l.State == "indeterminate") != redirect.uncertain {
					t.Fatalf("redirect %s: %+v", redirect.name, l)
				}
			}
		})
	}
}

func TestNuGetLinksRedirectInSharedProps(t *testing.T) {
	files := map[string]string{"a/A.csproj": `<Project><ItemGroup><PackageReference Include="Example.Core" Version="1.0.0"/></ItemGroup></Project>`, "a/packages.lock.json": nugetLock, "b/B.csproj": `<Project/>`, "b/Directory.Build.props": `<Project><PropertyGroup><NuGetLockFilePath>../a/packages.lock.json</NuGetLockFilePath></PropertyGroup></Project>`}
	u := adapterUnit(t, files, "nuget:a/A.csproj")
	for _, l := range u.NuGetLinks.Links {
		if l.State != "indeterminate" {
			t.Fatalf("shared redirect: %+v", l)
		}
	}
}

func TestNuGetLinkTypeCaseAndMalformedLock(t *testing.T) {
	for _, tc := range []struct {
		typ  string
		want string
	}{{"direct", "match"}, {"DIRECT", "match"}, {"bogus", "indeterminate"}} {
		t.Run(tc.typ, func(t *testing.T) {
			lock := fmt.Sprintf(`{"version":2,"dependencies":{"net8.0":{"Example.Core":{"type":%q,"requested":"[1.0.0, )","resolved":"1.0.0"}}}}`, tc.typ)
			u := adapterUnit(t, map[string]string{"A.csproj": `<Project><ItemGroup><PackageReference Include="Example.Core" Version="1.0.0"/></ItemGroup></Project>`, "packages.lock.json": lock}, "nuget:A.csproj")
			if u.NuGetLinks == nil || len(u.NuGetLinks.Links) != 1 || u.NuGetLinks.Links[0].State != tc.want {
				t.Fatalf("%+v", u.NuGetLinks)
			}
		})
	}
}

func TestNuGetSourceParsingSpendsBudget(t *testing.T) {
	source := []byte(`<Project><ItemGroup><PackageReference Include="Example.Core" Version="1.0.0"/></ItemGroup><PropertyGroup><NuGetLockFilePath>other.lock.json</NuGetLockFilePath></PropertyGroup></Project>`)
	index := nugetIndex{linkWork: 8}
	result := parseNuGetSource(source, &index)
	if !result.truncated || !result.uncertain || index.linkWork != 0 {
		t.Fatalf("source=%+v remaining=%d", result, index.linkWork)
	}
	if len(result.refs) != 1 {
		t.Fatalf("lost earlier observation: %+v", result)
	}
}

func TestNuGetSourceSizeSpendsBudgetBeforeParsing(t *testing.T) {
	index := nugetIndex{linkWork: 1}
	result := parseNuGetSource([]byte(`<Project>`+strings.Repeat(" ", 8192)+`</Project>`), &index)
	if !result.truncated || !result.uncertain || index.linkWork != 1 {
		t.Fatalf("source=%+v remaining=%d", result, index.linkWork)
	}
}

func TestEmptyNuGetVersionsDoNotInherit(t *testing.T) {
	for _, item := range []string{
		`<PackageReference Include="Example.Core" Version=""/>`,
		`<PackageReference Include="Example.Core"><Version/></PackageReference>`,
		`<PackageReference Include="Example.Core" Exclude="Example.Core"/>`,
		`<PackageReference Include="Example.Core"><Version>2.<Other/>0.0</Version></PackageReference>`,
	} {
		u := adapterUnit(t, map[string]string{"App.csproj": "<Project><ItemGroup>" + item + "</ItemGroup></Project>", "Directory.Packages.props": nugetProps, "packages.lock.json": nugetLock}, "nuget:App.csproj")
		if u.NuGetLinks == nil || len(u.NuGetLinks.Links) == 0 || u.NuGetLinks.Status != "partial" {
			t.Fatalf("%s: %+v", item, u.NuGetLinks)
		}
		for _, l := range u.NuGetLinks.Links {
			if l.State != "indeterminate" {
				t.Fatalf("%s: %+v", item, l)
			}
		}
	}
}

func TestNuGetLinksUnsupportedPackageItemsAndMetadata(t *testing.T) {
	for _, body := range []string{
		`<Project><ItemGroup><PackageReference Include="Example.Core" Version="1.0.0" PrivateAssets="all"/></ItemGroup></Project>`,
		`<Project><ItemGroup><PackageReference Include="Example.Core" Version="1.0.0"/><GlobalPackageReference Include="Example.Global" Version="1.0.0"/></ItemGroup></Project>`,
		`<Project><ItemGroup><PackageReference Include="Example.Core" Version="1.0.0"/><PackageDownload Include="Example.Tool" Version="[1.0.0]"/></ItemGroup></Project>`,
		`<Project><ItemGroup><PackageReference Include="Example.Core" Version="1.0.0"><PrivateAssets>all</PrivateAssets></PackageReference></ItemGroup></Project>`,
		`<Project><ItemGroup><PackageReference Include="Example.Core" Version="1.0.0"><ExcludeAssets>all</ExcludeAssets></PackageReference></ItemGroup></Project>`,
	} {
		u := adapterUnit(t, map[string]string{"A.csproj": body, "packages.lock.json": nugetLock}, "nuget:A.csproj")
		if u.NuGetLinks == nil || u.NuGetLinks.Status != "partial" {
			t.Fatalf("%s: %+v", body, u.NuGetLinks)
		}
		for _, l := range u.NuGetLinks.Links {
			if l.State != "indeterminate" {
				t.Fatalf("%s: %+v", body, l)
			}
		}
	}
}

func TestNuGetLinksUnavailableCentralInput(t *testing.T) {
	files := adapterFiles(map[string]string{"Directory.Packages.props": nugetProps, "sub/A.csproj": `<Project><Import Project="Directory.Packages.props"/><ItemGroup><PackageReference Include="Example.Core" Version="1.0.0"/></ItemGroup></Project>`, "sub/Directory.Packages.props": `<Project/>`, "sub/packages.lock.json": nugetLock})
	for i := range files {
		if files[i].Path == "sub/Directory.Packages.props" {
			files[i].Status = "unreadable"
			files[i].Data = nil
			files[i].SHA256 = ""
		}
	}
	units, _, _ := buildAdapters(files, nil, AdapterLimits{})
	if len(units) != 1 || units[0].NuGetLinks == nil || len(units[0].NuGetLinks.Links) == 0 {
		t.Fatalf("%+v", units)
	}
	for _, l := range units[0].NuGetLinks.Links {
		if l.CentralPath != "sub/Directory.Packages.props" || l.State != "indeterminate" {
			t.Fatalf("%+v", l)
		}
	}
}

func TestNuGetLinksGlobalReferenceInCentralProps(t *testing.T) {
	props := `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="Example.Core" Version="2.0.0"/><GlobalPackageReference Include="Example.Global" Version="1.0.0"/></ItemGroup></Project>`
	u := adapterUnit(t, map[string]string{"A.csproj": `<Project><ItemGroup><PackageReference Include="Example.Core"/></ItemGroup></Project>`, "Directory.Packages.props": props, "packages.lock.json": nugetLock}, "nuget:A.csproj")
	if u.NuGetLinks == nil || u.NuGetLinks.Status != "partial" || len(u.NuGetLinks.Links) == 0 {
		t.Fatalf("%+v", u.NuGetLinks)
	}
	for _, l := range u.NuGetLinks.Links {
		if l.State != "indeterminate" {
			t.Fatalf("%+v", l)
		}
	}
}

func TestNuGetLinksOnlyGlobalReferences(t *testing.T) {
	props := `<Project><ItemGroup><GlobalPackageReference Include="Example.Core" Version="1.0.0"/></ItemGroup></Project>`
	u := adapterUnit(t, map[string]string{"A.csproj": "<Project/>", "Directory.Packages.props": props, "packages.lock.json": nugetLock}, "nuget:A.csproj")
	if u.NuGetLinks == nil || u.NuGetLinks.Status != "partial" || len(u.NuGetLinks.Links) != 0 {
		t.Fatalf("global items are not project references: %+v", u.NuGetLinks)
	}
}

func TestNuGetCentralVersionMetadataParity(t *testing.T) {
	for _, item := range []string{
		`<PackageVersion Include="Example.Core" Version="2.0.0" ExcludeAssets="all"/>`,
		`<PackageVersion Include="Example.Core" Version="2.0.0"><ExcludeAssets>all</ExcludeAssets></PackageVersion>`,
	} {
		props := strings.Replace(nugetProps, `<PackageVersion Include="Example.Core" Version="2.0.0"/>`, item, 1)
		u := adapterUnit(t, map[string]string{"A.csproj": `<Project><ItemGroup><PackageReference Include="Example.Core"/></ItemGroup></Project>`, "Directory.Packages.props": props, "packages.lock.json": nugetLock}, "nuget:A.csproj")
		if u.NuGetLinks == nil || u.NuGetLinks.Status != "partial" || len(u.NuGetLinks.Links) != 3 {
			t.Fatal(u.NuGetLinks)
		}
		for _, l := range u.NuGetLinks.Links {
			if l.State != "indeterminate" {
				t.Fatalf("%s: %+v", item, l)
			}
		}
	}
}

func TestNuGetLinksDistinguishNoLockStaticDeclarations(t *testing.T) {
	for _, tc := range []struct {
		name, ref, props string
		safe             bool
	}{
		{"literal", `<PackageReference Include="Example.Core" Version="2.0.0"/>`, "", true},
		{"central", `<PackageReference Include="Example.Core"/>`, nugetProps, true},
		{"private", `<PackageReference Include="Example.Core" Version="2.0.0" PrivateAssets="all"/>`, "", false},
		{"conditional", `<PackageReference Include="Example.Core" Condition="x"/>`, nugetProps, false},
		{"central_private", `<PackageReference Include="Example.Core" PrivateAssets="all"/>`, nugetProps, false},
		{"central_condition", `<PackageReference Include="Example.Core"/>`, strings.Replace(nugetProps, `Include="Example.Core"`, `Include="Example.Core" Condition="x"`, 1), false},
		{"range", `<PackageReference Include="Example.Core" Version="[1,3)"/>`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"a/A.csproj": "<Project><ItemGroup>" + tc.ref + "</ItemGroup></Project>"}
			if tc.props != "" {
				files["Directory.Packages.props"] = tc.props
			}
			u := adapterUnit(t, files, "nuget:a/A.csproj")
			if u.NuGetLinks == nil || len(u.NuGetLinks.Links) != 1 {
				t.Fatalf("no link: %+v", u)
			}
			l := u.NuGetLinks.Links[0]
			if (l.Reason == "lock_evidence_unavailable") != tc.safe || l.State != "indeterminate" || l.LockPath != "" || l.TargetGroup != "" {
				t.Fatalf("static/restore distinction lost: %+v", l)
			}
		})
	}
}
