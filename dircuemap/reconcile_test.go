package dircuemap_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/schema"
)

func evidenceHash(v []byte) string { return fmt.Sprintf("%x", sha256.Sum256(v)) }
func cyclone(components, extra string) dircuemap.ReportAttachment {
	return dircuemap.ReportAttachment{Kind: "cyclonedx-json", Data: []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","version":1,"components":[` + components + `]` + extra + `}`)}
}

const lib = `{"type":"library","name":"lib","bom-ref":"l","purl":"pkg:maven/org.example/lib@1"}`
const rootMetadata = `,"metadata":{"component":{"type":"application","name":"app","bom-ref":"r"}}`

func bind(s []byte, a dircuemap.ReportAttachment, member string) dircuemap.ReportBinding {
	return dircuemap.ReportBinding{ReportSHA256: evidenceHash(a.Data), SnapshotSHA256: evidenceHash(s), Scope: "all", Coverage: "complete", MemberID: member}
}
func reconcile(t *testing.T, s []byte, reports []dircuemap.ReportAttachment, opts dircuemap.ReconcileOptions) *dircuemap.Reconciliation {
	t.Helper()
	out, err := dircuemap.Reconcile(s, reports, opts)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	data := snapshotBytes(t, out)
	if len(data)+1 > out.Limits.OutputBytes {
		t.Fatal("exceeded result bound")
	}
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	if err := schema.ValidateReconciliation(v); err != nil {
		t.Fatal(err)
	}
	if out.Snapshot.SHA256 != evidenceHash(s) {
		t.Fatal("lost snapshot byte identity")
	}
	return out
}

func TestReconcileScopedGraph(t *testing.T) {
	s := saveFixture(t, map[string]string{"a/pom.xml": fixturePOM, "b/pom.xml": fixturePOM, "z/pom.xml": fixturePOM}, snapshotOptions())
	a := cyclone(`{"type":"application","name":"a","purl":"pkg:maven/demo/a@1","bom-ref":"a","evidence":{"occurrences":[{"location":"./a/pom.xml"}]}},
 {"type":"application","name":"b","purl":"pkg:maven/demo/b@1","bom-ref":"b"},
 {"type":"library","name":"mid","purl":"pkg:maven/demo/mid@1","bom-ref":"m"},
 {"type":"library","name":"other","purl":"pkg:maven/demo/other@1","bom-ref":"o"},`+lib,
		`,"dependencies":[{"ref":"a","dependsOn":["l"]},{"ref":"b","dependsOn":["m"]},{"ref":"l","dependsOn":["m"]},{"ref":"m","dependsOn":["l"]},{"ref":"o","dependsOn":[]}]`)
	first, second := bind(s, a, "a/pom.xml"), bind(s, a, "b/pom.xml")
	second.RootRefSHA256 = evidenceHash([]byte("b"))
	opts := dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{second, first}}
	reports := []dircuemap.ReportAttachment{a, a}
	out := reconcile(t, s, reports, opts)
	r := out.Reports[0]
	if len(out.Reports) != 1 || r.Copies != 2 || len(r.Bindings) != 2 || r.Shape != "repo_wide" || !r.HasOccurrences || len(r.RootedUnits) != 2 || r.Shared != 2 || r.Unreachable != 1 || r.Unattributed != 1 || r.GraphCoverage != "complete" {
		t.Fatalf("graph: %+v", r)
	}
	if len(r.Units) != 3 || r.Units[2].Components != 0 || r.Units[2].Reports != 0 || r.Units[0].Reports != 1 || r.Units[0].Components != 3 {
		t.Fatalf("attribution: %+v", r.Units)
	}
	if len(r.Comparisons) != 3 || r.Comparisons[0].Status != "supported_match" || r.Comparisons[0].DirectEdge != "direct" || r.Comparisons[1].DirectEdge != "transitive_only" || r.Comparisons[1].Status != "indeterminate" || r.Comparisons[2].Status != "indeterminate" {
		t.Fatalf("sibling leak: %+v", r.Comparisons)
	}
	slices.Reverse(opts.Bindings)
	if !reflect.DeepEqual(out, reconcile(t, s, reports, opts)) {
		t.Fatal("binding order affected evidence")
	}
	for _, limits := range []dircuemap.ReconcileLimits{{Components: 2}, {Edges: 1}, {Visits: 1}, {Rows: 1}, {OutputBytes: 6400}} {
		opts.Limits = limits
		limited := reconcile(t, s, reports, opts)
		if limited.Coverage != "partial" || limited.Summary.Missing > 0 || (limits.Visits > 0 && limited.Summary.OmittedTraversals == 0) || (limits.Rows > 0 && limited.OmittedRows == 0) {
			t.Fatalf("%+v not qualified: %+v", limits, limited)
		}
	}
}

func TestReconcileIndependentReports(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	reports := []dircuemap.ReportAttachment{cyclone(lib, ""), cyclone(lib, rootMetadata), cyclone(strings.Replace(lib, "@1", "@2", 1), ""), cyclone("", "")}
	opts := dircuemap.ReconcileOptions{}
	for _, a := range reports {
		opts.Bindings = append(opts.Bindings, bind(s, a, "pom.xml"))
	}
	out := reconcile(t, s, reports, opts)
	summary := out.Summary
	if summary.UniqueMatches != 1 || summary.Missing != 1 || summary.Conflicts != 1 || summary.DuplicatePURLCount != 1 || summary.Disagreements != 1 || summary.Units[0].Reports != 4 {
		t.Fatalf("%+v: %+v", summary, out.Reports)
	}
	slices.Reverse(reports)
	if !reflect.DeepEqual(out, reconcile(t, s, reports, opts)) {
		t.Fatal("attachment order affected evidence")
	}
	for _, h := range []string{"a", "b"} {
		added := cyclone(strings.TrimSuffix(lib, "}")+`,"hashes":[{"alg":"SHA-256","content":"`+strings.Repeat(h, 64)+`"}]}`, "")
		reports = append(reports, added)
		opts.Bindings = append(opts.Bindings, bind(s, added, "pom.xml"))
	}
	out = reconcile(t, s, reports, opts)
	if out.Summary.ConflictingIdentities != 4 || !slices.Contains(out.Reasons, "conflicting_package_hashes") {
		t.Fatalf("lost cross-report conflict: %+v", out)
	}
}

func TestReconcileGraphUncertainty(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	for _, tc := range []struct {
		name, components, extra, adjacency string
		complete                           bool
	}{
		{"empty", "", `,"dependencies":[{"ref":"r","dependsOn":[]}]`, "empty", true},
		{"implicit-leaf", "", `,"dependencies":[{"ref":"r"}]`, "empty", true},
		{"missing", "", `,"dependencies":[{"ref":"other","dependsOn":[]}]`, "missing", false},
		{"dangling", "", `,"dependencies":[{"ref":"r","dependsOn":["lost"]}]`, "present", false},
		{"opaque", `{"type":"library","name":"unknown","bom-ref":"q"}`, `,"dependencies":[{"ref":"r","dependsOn":["q"]}]`, "present", false},
		{"duplicate", lib + "," + lib, `,"dependencies":[{"ref":"r","dependsOn":["l"]}]`, "present", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := cyclone(tc.components, rootMetadata+tc.extra)
			r := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "pom.xml")}}).Reports[0]
			if len(r.RootedUnits) != 1 || r.RootedUnits[0].Adjacency != tc.adjacency || r.RootedUnits[0].Complete != tc.complete || (r.Comparisons[0].Status == "missing_from_report") != tc.complete {
				t.Fatalf("uncertain graph: %+v", r)
			}
		})
	}
}

func TestReconcileProvenance(t *testing.T) {
	opts := snapshotOptions()
	ctx := strings.Repeat("1", 64)
	opts.Contexts = []dircuemap.GenerationContext{{Kind: "member", ID: "pom.xml", Scope: "all", SHA256: ctx}}
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM, "legacy.jar": "bytes"}, opts)
	a := cyclone(lib, "")
	b := bind(s, a, "pom.xml")
	b.ContextSHA256 = ctx
	run := func(binding dircuemap.ReportBinding) dircuemap.ReconciledReport {
		return reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{binding}}).Reports[0]
	}
	if r := run(b); r.Bindings[0].ContextStatus != "matched_assertion" || r.Comparisons[0].Status != "supported_match" {
		t.Fatalf("valid binding: %+v", r)
	}
	for _, mutate := range []func(*dircuemap.ReportBinding){
		func(b *dircuemap.ReportBinding) { b.SnapshotSHA256 = "" }, func(b *dircuemap.ReportBinding) { b.SnapshotSHA256 = ctx }, func(b *dircuemap.ReportBinding) { b.ContextSHA256 = "" }, func(b *dircuemap.ReportBinding) { b.ContextSHA256 = strings.Repeat("2", 64) }, func(b *dircuemap.ReportBinding) { b.SourceTree = strings.Repeat("f", 40) }, func(b *dircuemap.ReportBinding) { b.Scope = "runtime" }, func(b *dircuemap.ReportBinding) { b.RootRefSHA256 = ctx },
	} {
		v := b
		mutate(&v)
		if r := run(v); r.Comparisons[0].Status != "indeterminate" {
			t.Fatalf("unsupported binding: %+v", r)
		}
	}
	saved, err := dircuemap.ReadSnapshot(s)
	if err != nil {
		t.Fatal(err)
	}
	loose := bind(s, a, "")
	for _, v := range saved.Targets.Entries {
		if v.Path == "legacy.jar" {
			loose.TargetID = v.ID
		}
	}
	if r := run(loose); loose.TargetID == "" || r.Attributions[0].TargetID != loose.TargetID || r.Units[0].Reports != 0 || r.Comparisons[0].Status != "indeterminate" {
		t.Fatalf("artifact binding: %+v", r)
	}
	invalid := loose
	invalid.MemberID = "pom.xml"
	implicit := b
	implicit.UnitID = "maven:pom.xml"
	for _, bindings := range [][]dircuemap.ReportBinding{{invalid}, {b, b}, {b, implicit}, {{ReportSHA256: ctx}}, {{ReportSHA256: b.ReportSHA256, MemberID: "elsewhere"}}} {
		if _, err := dircuemap.Reconcile(s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: bindings}); err == nil {
			t.Fatalf("accepted %+v", bindings)
		}
	}
}

func TestReconcileInputBoundsAndLegacy(t *testing.T) {
	s := saveFixture(t, map[string]string{"packages.config": `<packages><package id="Legacy" version="1.0.0" /></packages>`}, snapshotOptions())
	a := cyclone("", "")
	if out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{}); !slices.Contains(out.Reasons, "legacy_packages_directness_unknown") {
		t.Fatal(out.Reasons)
	}
	for _, reports := range [][]dircuemap.ReportAttachment{nil, make([]dircuemap.ReportAttachment, 33), {{Kind: "cyclonedx-json", Data: []byte(`{"components":[],"components":[]}`)}}, {{Kind: "unknown", Data: a.Data}}, {a, {Kind: "syft-json", Data: a.Data}}} {
		if _, err := dircuemap.Reconcile(s, reports, dircuemap.ReconcileOptions{}); err == nil {
			t.Fatal("invalid report accepted")
		}
	}
	for _, l := range []dircuemap.ReconcileLimits{{Visits: -1}, {OutputBytes: 10}, {Rows: 65537}} {
		if _, err := dircuemap.Reconcile(s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Limits: l}); err == nil {
			t.Errorf("accepted %+v", l)
		}
	}
}

func TestReconcileFrameworksAndRuntimes(t *testing.T) {
	s := saveFixture(t, map[string]string{
		"Directory.Packages.props": `<Project><PropertyGroup><ManagePackageVersionsCentrally>true</ManagePackageVersionsCentrally></PropertyGroup><ItemGroup><PackageVersion Include="Example.Core" Version="2.0.0"/></ItemGroup></Project>`,
		"App.csproj":               `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFrameworks>net8.0;net9.0</TargetFrameworks><RuntimeIdentifiers>linux-x64;win-x64</RuntimeIdentifiers></PropertyGroup><ItemGroup><PackageReference Include="Example.Core"/></ItemGroup></Project>`,
	}, snapshotOptions())
	a := cyclone(`{"type":"application","name":"one","bom-ref":"a","purl":"pkg:nuget/one@1"},
 {"type":"application","name":"two","bom-ref":"b","purl":"pkg:nuget/two@1"},
 {"type":"library","name":"Example.Core","bom-ref":"pkg","purl":"pkg:nuget/EXAMPLE.CORE@2.0.0","evidence":{"occurrences":[{"location":"App.csproj"}]}}`,
		`,"dependencies":[{"ref":"a","dependsOn":["pkg"]},{"ref":"b","dependsOn":[]},{"ref":"pkg","dependsOn":[]}]`)
	one := bind(s, a, "App.csproj")
	one.Framework, one.Runtime, one.RootRefSHA256 = "net8.0", "linux-x64", evidenceHash([]byte("a"))
	two := one
	two.Framework, two.Runtime, two.RootRefSHA256 = "net9.0", "win-x64", evidenceHash([]byte("b"))
	run := func(bs ...dircuemap.ReportBinding) []dircuemap.PackageComparison {
		return reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: bs}).Reports[0].Comparisons
	}
	rows := run(one, two)
	if len(rows) != 2 || rows[0].DirectEdge != "direct" || rows[0].Status != "supported_match" || rows[0].VersionSource != "Directory.Packages.props" || rows[1].DirectEdge != "unreachable" || rows[1].Status != "indeterminate" {
		t.Fatalf("framework leakage: %+v", rows)
	}
	one.RootRefSHA256 = ""
	two.RootRefSHA256 = ""
	for _, row := range run(one, two) {
		if row.Status != "indeterminate" {
			t.Fatalf("shared occurrence supplied a target: %+v", row)
		}
	}
}

func TestReconcileGitTreeAndSyft(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"pom.xml": fixturePOM})
	git := scopeGitFixture(t, root)
	opts := snapshotOptions()
	opts.Map.Source = "git"
	opts.Map.Revision = "HEAD"
	a := dircuemap.ReportAttachment{Kind: "syft-json", Data: []byte(`{"descriptor":{"name":"syft","version":"1.52.0"},"schema":{"version":"16.1.10"},"source":{"type":"directory","id":"src"},"artifacts":[{"id":"lib","name":"lib","type":"java-archive","version":"1","purl":"pkg:maven/org.example/lib@1?type=jar","locations":[{"path":"/pom.xml"}]}]}`)}
	b := dircuemap.ReportBinding{ReportSHA256: evidenceHash(a.Data), SourceTree: git("rev-parse", "HEAD^{tree}"), MemberID: "pom.xml", Scope: "runtime", Coverage: "complete"}
	for _, workers := range []int{1, 4} {
		opts.Map.Workers = workers
		snap, err := dircuemap.Snapshot(t.Context(), root, opts)
		if err != nil {
			t.Fatal(err)
		}
		out := reconcile(t, snapshotBytes(t, snap), []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{b}})
		r := out.Reports[0]
		if r.SourceStatus != "matched_assertion" || r.Generator != "syft" || r.GeneratorVersion != "1.52.0" || !r.HasOccurrences || r.Comparisons[0].Status != "supported_match" || r.Comparisons[0].DirectEdge != "unknown" {
			t.Fatalf("tree binding: %+v", r)
		}
	}
}

func TestReconcileNuGetDirectRemovalPreservesTransitivePresence(t *testing.T) {
	const direct = `<PackageReference Include="Leaf" Version="1.0.0"/>`
	const project = `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><PackageReference Include="Parent" Version="2.0.0"/>` + direct + `</ItemGroup></Project>`
	const inventory = `{"type":"library","name":"Leaf","purl":"pkg:nuget/leaf@1.0.0","bom-ref":"leaf"},
 {"type":"library","name":"Parent","purl":"pkg:nuget/Parent@2.0.0","bom-ref":"parent"}`
	const graph = `,"dependencies":[{"ref":"r","dependsOn":["parent"]},{"ref":"parent","dependsOn":["leaf"]},{"ref":"leaf","dependsOn":[]}]`
	for _, removed := range []bool{false, true} {
		source, edges := project, strings.Replace(graph, `["parent"]`, `["parent","leaf"]`, 1)
		if removed {
			source, edges = strings.Replace(project, direct, "", 1), graph
		}
		s := saveFixture(t, map[string]string{"App.csproj": source}, snapshotOptions())
		a := cyclone(inventory, rootMetadata+edges)
		r := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "App.csproj")}}).Reports[0]
		if removed {
			if len(r.Comparisons) != 1 || r.Comparisons[0].Key != "parent" || r.Components[1].Reachability != "transitive" {
				t.Fatalf("continued transitive presence: %+v", r)
			}
		} else if len(r.Comparisons) != 2 || r.Components[1].Reachability != "direct" {
			t.Fatalf("direct relationship missing: %+v", r)
		}
		for _, row := range r.Comparisons {
			if row.Status != "supported_match" {
				t.Fatalf("unexpected comparison: %+v", row)
			}
		}
	}
}

func TestReconcileSharedWorkspace(t *testing.T) {
	s := saveFixture(t, map[string]string{
		"package.json":            `{"name":"root","private":true,"workspaces":["packages/*"]}`,
		"packages/a/package.json": `{"name":"a","dependencies":{"dep":"1.0.0"}}`,
		"packages/b/package.json": `{"name":"b","dependencies":{"dep":"1.0.0"}}`,
	}, snapshotOptions())
	a := cyclone(`{"type":"library","name":"dep","purl":"pkg:npm/dep@1.0.0","evidence":{"occurrences":[{"location":"packages/a/package.json"}]}}`, "")
	opts := dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "packages/a/package.json"), bind(s, a, "packages/b/package.json")}}
	r := reconcile(t, s, []dircuemap.ReportAttachment{a}, opts).Reports[0]
	if len(r.Comparisons) != 2 || r.Comparisons[0].UnitID != r.Comparisons[1].UnitID || r.Comparisons[0].Status != "supported_match" || r.Comparisons[1].Status != "indeterminate" || r.Comparisons[1].Attribution != "unattributed" {
		t.Fatalf("workspace member mismatch: %+v", r)
	}
}

func TestReconcileCompositionCoverage(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	for _, aggregate := range []string{
		"complete", "not_specified", "unknown", "incomplete",
		"incomplete_first_party_only", "incomplete_third_party_only",
		"incomplete_first_party_proprietary_only", "incomplete_third_party_proprietary_only",
		"incomplete_first_party_opensource_only", "incomplete_third_party_opensource_only",
	} {
		t.Run(aggregate, func(t *testing.T) {
			a := cyclone("", `,"compositions":[{"aggregate":"`+aggregate+`"},{"aggregate":"complete","assemblies":["app"]}]`)
			out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "pom.xml")}})
			r := out.Reports[0]
			if !slices.Equal(r.CompositionAggregates, slices.Compact([]string{"complete", aggregate})) {
				t.Fatalf("aggregates: %v", r.CompositionAggregates)
			}
			partial := aggregate != "complete" && aggregate != "not_specified"
			if (r.Coverage == "partial") != partial || (out.Coverage == "partial") != partial ||
				slices.Contains(r.Reasons, "composition_incomplete") != partial ||
				(r.Comparisons[0].Status == "missing_from_report") == partial {
				t.Fatalf("composition coverage: %+v", r)
			}
		})
	}
}

func TestReconcileDecoderFacts(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	a := dircuemap.ReportAttachment{Kind: "cyclonedx-json", Data: []byte(`{
		"bomFormat":"CycloneDX","specVersion":"1.7","components":[
		  {"type":"future","name":"lib","purl":"pkg:maven/org.example/lib@1","scope":"excluded"},
		  {"type":"platform","name":"lib","purl":"pkg:maven/org.example/lib@1","scope":"required"}]}`)}
	out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "pom.xml")}})
	r := out.Reports[0]
	if out.SchemaVersion != dircuemap.ReconciliationSchemaVersion || r.SpecVersion != "1.7" ||
		!slices.Contains(r.Reasons, "unsupported_component_type") || r.OpaqueNodes != 1 ||
		len(r.Components) != 2 || r.Components[0].Scope != "excluded" || r.Components[0].PURL != "" ||
		r.Components[1].Scope != "required" || !slices.Equal(r.Comparisons[0].Components, []int{1}) {
		t.Fatalf("unexpected public facts: %+v", r)
	}
}

func TestReconcileGoModulePlatformQualifiers(t *testing.T) {
	s := saveFixture(t, map[string]string{"go.mod": "module example.org/app\n\ngo 1.23\n\nrequire example.org/lib v1.2.3\n"}, snapshotOptions())
	a := cyclone(`{"type":"library","group":"example.org","name":"lib","purl":"pkg:golang/example.org/lib@v1.2.3?goos=linux&type=module&goarch=amd64"}`, "")
	out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "go.mod")}})
	r := out.Reports[0]
	if len(r.Comparisons) != 1 || r.Comparisons[0].Status != "supported_match" || r.Comparisons[0].Key != "example.org/lib" {
		t.Fatalf("qualified Go module: %+v", r)
	}
}
