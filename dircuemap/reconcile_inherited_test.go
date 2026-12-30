package dircuemap_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

const parentGAV = `<groupId>example</groupId><artifactId>parent</artifactId><version>1</version>`
const inheritedLib = `<dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>1</version></dependency>`

func managedLib(scope string) string {
	return "<dependencyManagement><dependencies>" + strings.Replace(inheritedLib, "</dependency>", scope+"</dependency>", 1) + "</dependencies></dependencyManagement>"
}

func TestReconcileMavenInheritedScope(t *testing.T) {
	const parent = "<parent>" + parentGAV + "</parent>"
	const child = `<artifactId>app</artifactId>`
	const test = "<scope>test</scope>"
	const compile = "<scope>compile</scope>"
	const unknown = "maven_inherited_scope_unknown"
	for _, tc := range []struct {
		name, parentContents, parentRef, member, declarationScope, scope, reason string
	}{
		{"root", "", "", "pom.xml", "", "compile", ""},
		{"local_no_management", "<packaging>pom</packaging>", parent, "m/pom.xml", "", "compile", ""},
		{"local_no_scope", managedLib(""), parent, "m/pom.xml", "", "compile", ""},
		{"local_test", managedLib(test), parent, "m/pom.xml", "", "test", "dependency_scope_incompatible_or_unmodeled"},
		{"local_runtime", managedLib("<scope>runtime</scope>"), parent, "m/pom.xml", "", "runtime", ""},
		{"local_explicit_override", managedLib(test), parent, "m/pom.xml", compile, "compile", ""},
		{"local_other_type", managedLib("<type>war</type>" + test), parent, "m/pom.xml", "", "compile", ""},
		{"local_other_classifier", managedLib("<classifier>tests</classifier>" + test), parent, "m/pom.xml", "", "compile", ""},
		{"external_default", "", parent, "pom.xml", "", "", unknown},
		{"external_default_explicit_scope", "", parent, "pom.xml", compile, "compile", ""},
		{"external_repository", "", "<parent>" + parentGAV + "<relativePath/></parent>", "pom.xml", "", "", unknown},
		{"external_repository_explicit_scope", "", "<parent>" + parentGAV + "<relativePath/></parent>", "pom.xml", compile, "compile", ""},
		{"external_relative_explicit_scope", "", "<parent>" + parentGAV + "<relativePath>../pom.xml</relativePath></parent>", "pom.xml", compile, "compile", ""},
		{"external_grandparent", "<parent><groupId>g</groupId><artifactId>base</artifactId><version>1</version></parent>", parent, "m/pom.xml", "", "", unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{}
			if tc.parentContents != "" {
				files["pom.xml"] = "<project>" + parentGAV + tc.parentContents + "</project>"
			}
			files[tc.member] = "<project>" + tc.parentRef + child + "<dependencies>" + strings.Replace(inheritedLib, "</dependency>", tc.declarationScope+"</dependency>", 1) + "</dependencies></project>"
			s := saveFixture(t, files, snapshotOptions())
			empty, present := cyclone("", ""), cyclone(lib, "")
			var opts dircuemap.ReconcileOptions
			for _, r := range []dircuemap.ReportAttachment{empty, present} {
				b := bind(s, r, tc.member)
				b.Scope = "runtime"
				opts.Bindings = append(opts.Bindings, b)
			}
			out := reconcile(t, s, []dircuemap.ReportAttachment{empty, present}, opts)
			for _, r := range out.Reports {
				want := "indeterminate"
				if tc.reason == "" {
					want = "missing_from_report"
					if r.SHA256 == evidenceHash(present.Data) {
						want = "supported_match"
					}
				}
				if len(r.Comparisons) != 1 || r.Comparisons[0].Status != want || r.Comparisons[0].DeclaredScope != tc.scope || r.Comparisons[0].Reason != tc.reason {
					t.Errorf("want %s %s %s, got %+v", want, tc.scope, tc.reason, r.Comparisons)
				}
			}
		})
	}
}

func TestReconcileInheritedDeclarations(t *testing.T) {
	for _, tc := range []struct {
		name, member, source, key string
		files                     map[string]string
	}{
		{"nuget", "app/App.csproj", "Directory.Build.props", "serilog", map[string]string{
			"Directory.Build.props": `<Project><ItemGroup><PackageReference Include="Serilog" Version="3.1.1"/></ItemGroup></Project>`,
			"app/App.csproj":        `<Project Sdk="Microsoft.NET.Sdk"/>`,
		}},
		{"maven", "app/pom.xml", "pom.xml", "org.example:lib", map[string]string{
			"pom.xml":     "<project>" + parentGAV + "<dependencies>" + inheritedLib + "</dependencies></project>",
			"app/pom.xml": "<project><parent>" + parentGAV + "</parent><artifactId>app</artifactId></project>",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := saveFixture(t, tc.files, snapshotOptions())
			a := cyclone("", "")
			out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, tc.member)}})
			r := out.Reports[0]
			i := slices.IndexFunc(r.Comparisons, func(row dircuemap.PackageComparison) bool {
				return row.MemberID == tc.member && row.Key == tc.key && row.VersionSource == tc.source
			})
			if i < 0 {
				t.Fatalf("inherited declaration omitted: %+v", r.Comparisons)
			}
			row := r.Comparisons[i]
			if tc.name == "nuget" {
				if out.Coverage != "partial" || !slices.Contains(out.Reasons, "inherited_declarations_unreconciled") || row.Reason != "inherited_declarations_unreconciled" || row.Status != "indeterminate" {
					t.Fatalf("shared MSBuild input requires evaluation: %+v", out)
				}
			} else if row.Status != "missing_from_report" {
				t.Fatalf("parent dependency not attributed: %+v", row)
			}
		})
	}
}

func TestReconcileSharedNuGetManagementAndImports(t *testing.T) {
	const management = `<PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="Serilog" Version="3.1.1"/></ItemGroup>`
	const reference = `<ItemGroup><PackageReference Include="Log" Version="1.0.0"/></ItemGroup>`
	for _, tc := range []struct {
		name, path, imported, local string
		partial                     bool
	}{
		{"central_reference", "Directory.Packages.props", reference, "", true},
		{"mixed", "Directory.Packages.props", management + reference, `<ItemGroup><PackageReference Include="Serilog"/></ItemGroup>`, true},
		{"central_versions_only", "Directory.Packages.props", management, "", false},
		{"central_without_lock", "Directory.Packages.props", management, `<ItemGroup><PackageReference Include="Serilog"/></ItemGroup>`, false},
		{"targets", "Directory.Build.targets", reference, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := saveFixture(t, map[string]string{
				tc.path:      "<Project>" + tc.imported + "</Project>",
				"App.csproj": `<Project Sdk="Microsoft.NET.Sdk">` + tc.local + "</Project>",
			}, snapshotOptions())
			a := cyclone("", "")
			out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "App.csproj")}})
			const reason = "inherited_declarations_unreconciled"
			if slices.Contains(out.Reasons, reason) != tc.partial || slices.Contains(out.Reports[0].Reasons, reason) != tc.partial || tc.partial && out.Coverage != "partial" {
				t.Fatalf("unexpected shared input coverage: %+v", out)
			}
		})
	}
}
