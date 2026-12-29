package dircuemap_test

import (
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestReconcileNuGetLockFormats(t *testing.T) {
	const project = `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup><ItemGroup><PackageReference Include="Example.Core" Version="2.0.0"/></ItemGroup></Project>`
	const lock = `{"version":1,"dependencies":{"net8.0":{
		"EXAMPLE.CORE":{"type":"Direct","requested":"[2.0.0, )","resolved":"2.0.0"},
		"Other":{"type":"Transitive","resolved":"1.0.0"},
		"Sibling":{"type":"Project"}
	}}}`
	present := cyclone(`{"type":"library","name":"example.core","purl":"pkg:nuget/example.core@2.0.0"}`, "")
	absent := cyclone("", "")
	for _, tc := range []struct {
		name, lock string
		uncertain  bool
	}{
		{"no_lock", "", false},
		{"version_1", lock, false},
		{"version_2", strings.Replace(lock, `"version":1`, `"version":2`, 1), false},
		{"unsupported", strings.Replace(lock, `"version":1`, `"version":3`, 1), true},
		{"duplicate_id", strings.Replace(lock, `"Other"`, `"example.core"`, 1), true},
		{"unsupported_request", strings.Replace(lock, "[2.0.0, )", "[2.0.0, 3.0.0)", 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"App.csproj": project}
			if tc.lock != "" {
				files["packages.lock.json"] = tc.lock
			}
			s := saveFixture(t, files, snapshotOptions())
			reports := []dircuemap.ReportAttachment{present, absent}
			var opts dircuemap.ReconcileOptions
			for _, report := range reports {
				b := bind(s, report, "App.csproj")
				b.Framework = "net8.0"
				opts.Bindings = append(opts.Bindings, b)
			}
			out := reconcile(t, s, reports, opts)
			if len(out.Reports) != len(reports) {
				t.Fatalf("expected one result per report, got %d", len(out.Reports))
			}
			for _, r := range out.Reports {
				want := "missing_from_report"
				if tc.uncertain {
					want = "indeterminate"
				} else if r.SHA256 == evidenceHash(present.Data) {
					want = "supported_match"
				}
				if len(r.Comparisons) != 1 || r.Comparisons[0].Status != want || r.Comparisons[0].Key != "example.core" {
					t.Errorf("want %s for Example.Core, got %+v", want, r.Comparisons)
				}
			}
		})
	}
}
