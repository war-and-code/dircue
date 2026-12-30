package dircuemap_test

import (
	"fmt"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestReconcileNuGetLockEvidence(t *testing.T) {
	const reference = `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFrameworks>net8.0;net9.0</TargetFrameworks></PropertyGroup><ItemGroup><PackageReference Include="Example.Core"%s/></ItemGroup></Project>`
	const central = `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="EXAMPLE.CORE" Version="1.0.0"/></ItemGroup></Project>`
	const lock = `{"version":2,"dependencies":{"net8.0":{"Example.Core":{"type":"Direct","requested":"[%s, )","resolved":"%s"}},"net9.0":{"EXAMPLE.CORE":{"type":"Direct","requested":"[1.0.0, )","resolved":"1.0.0"}}}}`
	for _, tc := range []struct {
		name, requested, resolved, observed, framework, reason string
	}{
		{"agree", "1.0.0", "1.0.0", "1.0.0", "net8.0", ""},
		{"contradiction", "1.0.0", "2.0.0", "1.0.0", "net8.0", "nuget_lock_resolution_differs"},
		{"stale", "2.0.0", "1.0.0", "1.0.0", "net8.0", "nuget_lock_request_differs"},
		{"different_minimum", "1.0.0", "2.0.0", "2.0.0", "net8.0", "version_comparison_unresolved"},
		{"sibling_does_not_contradict", "2.0.0", "2.0.0", "1.0.0", "net9.0", ""},
	} {
		for _, mode := range []string{"direct", "central"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				files := map[string]string{"packages.lock.json": fmt.Sprintf(lock, tc.requested, tc.resolved)}
				version := ` Version="1.0.0"`
				if mode == "central" {
					version = ""
					files["Directory.Packages.props"] = central
				}
				files["App.csproj"] = fmt.Sprintf(reference, version)
				s := saveFixture(t, files, snapshotOptions())
				a := cyclone(`{"type":"library","name":"example.core","purl":"pkg:nuget/example.core@`+tc.observed+`"}`, "")
				b := bind(s, a, "App.csproj")
				b.Framework = tc.framework
				out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{b}})
				rows := out.Reports[0].Comparisons
				status := "indeterminate"
				if tc.reason == "" {
					status = "supported_match"
				}
				if len(rows) != 1 || rows[0].Status != status || rows[0].Reason != tc.reason || rows[0].DeclaredVersion != "1.0.0" || rows[0].ObservedVersion != tc.observed {
					t.Fatalf("want %s %s, got %+v", status, tc.reason, rows)
				}
			})
		}
	}
}
