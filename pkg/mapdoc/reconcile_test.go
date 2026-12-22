package mapdoc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/jsonschema"
)

func comparisonFixture() Document {
	d := Document{ResolutionUnits: &ResolutionReport{InventoryComplete: true, Units: []ResolutionUnit{{ID: "maven:pom.xml", Ecosystem: "maven", Members: []string{"a/pom.xml", "b/pom.xml"}, Coverage: ResolutionCoverage{LocalMembership: "complete", LocalInputs: "complete", ExternalInputs: "unknown"}}}}}
	for _, m := range []string{"a", "b"} {
		c := NewNode(NodeComponent, []string{m, m + "/pom.xml"}, "maven")
		c.Properties = map[string]string{"root": m}
		c.Facts = []Fact{{Kind: "declared_requirement", Name: "maven-dependency", Value: "org.example:lib:1.0", State: "declared", Coverage: Coverage{Status: CoverageComplete}, Evidence: []Evidence{{Path: m + "/pom.xml", Basis: BasisDeclaredConfig, SourceKind: SourceConfiguration, Rule: &Producer{ID: "componentmap", Version: "1"}}}}}
		d.Nodes = append(d.Nodes, c)
	}
	tool := NewNode(NodeToolRun, []string{"."}, "syft:attachment:0")
	tool.Properties = map[string]string{"tool": "syft", "binding": "verified", "report_kind": "syft-json", "package_scope": "all", "report_coverage": "complete", "covered_member_ids": `["a/pom.xml","b/pom.xml"]`}
	d.Nodes = append(d.Nodes, tool)
	p := NewNode(NodePackage, []string{"a/pom.xml"}, "lib:1")
	p.Properties = map[string]string{"purl": "pkg:maven/org.example/lib@1.0", "version": "1.0"}
	d.Nodes = append(d.Nodes, p)
	d.Edges = []Edge{NewEdge(EdgeAnalyzedBy, p.ID, tool.ID, ""), NewEdge(EdgePackagedIn, p.ID, d.Nodes[0].ID, "provider_location")}
	return d
}
func TestMemberAttributionAndReportIsolation(t *testing.T) {
	d := comparisonFixture()
	got := reconcileDependencies(d)
	if len(got.Comparisons) != 2 || got.Comparisons[0].State != "supported_match" || got.Comparisons[1].State != "missing_from_report" {
		t.Fatalf("%+v", got)
	}
	if got.Comparisons[0].Member != "a/pom.xml" || len(got.Comparisons[0].PackageIDs) != 1 || len(got.Comparisons[0].Declaration.Evidence) != 1 {
		t.Fatal("missing provenance")
	}
	// A report covering only A says nothing about B, even within one reactor.
	d.Nodes[2].Properties["covered_member_ids"] = `["a/pom.xml"]`
	got = reconcileDependencies(d)
	if got.Comparisons[1].State != "indeterminate" {
		t.Fatal(got)
	}
	other := d.Nodes[2]
	other.ID = "second-report"
	other.Properties = map[string]string{"tool": "syft", "binding": "verified", "report_kind": "cyclonedx-json", "package_scope": "all", "report_coverage": "complete", "covered_member_ids": `["b/pom.xml"]`}
	d.Nodes = append(d.Nodes, other)
	got = reconcileDependencies(d)
	for _, c := range got.Comparisons {
		if c.ReportID == other.ID && c.Member == "b/pom.xml" && c.State != "missing_from_report" {
			t.Fatal("cross report match")
		}
	}
}
func TestAbsenceRequiresEveryCoveragePrecondition(t *testing.T) {
	for _, tc := range []struct{ name, key, value string }{{"unverified", "binding", "unknown"}, {"asserted", "binding", "caller_asserted"}, {"mismatch", "binding", "mismatch"}, {"partial", "report_coverage", "partial"}, {"scope", "package_scope", "unknown"}, {"member", "covered_member_ids", `["a/pom.xml"]`}} {
		t.Run(tc.name, func(t *testing.T) {
			d := comparisonFixture()
			d.Nodes[2].Properties[tc.key] = tc.value
			got := reconcileDependencies(d)
			if got.Comparisons[1].State != "indeterminate" {
				t.Fatal(got.Comparisons[1])
			}
		})
	}
}
func TestScopesConditionsAndNonDirectDeclarations(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		properties             map[string]string
		state, condition, want string
	}{{"runtime test", map[string]string{"maven_scope": "test"}, "declared", "", "scope_excluded"}, {"classified test", map[string]string{"maven_scope": "test", "maven_classifier": "tests"}, "declared", "", "scope_excluded"}, {"provided", map[string]string{"maven_scope": "provided"}, "declared", "", "scope_excluded"}, {"optional", map[string]string{"maven_optional": "true"}, "declared", "", "indeterminate"}, {"profile", nil, "conditional", "profile=x", "indeterminate"}, {"property", nil, "unresolved", "", "indeterminate"}, {"empty scope", map[string]string{"maven_scope": ""}, "declared", "", "indeterminate"}} {
		t.Run(tc.name, func(t *testing.T) {
			d := comparisonFixture()
			d.Nodes[2].Properties["package_scope"] = "runtime"
			f := &d.Nodes[1].Facts[0]
			f.Properties, f.State, f.Condition = tc.properties, tc.state, tc.condition
			if got := reconcileDependencies(d).Comparisons[1]; got.State != tc.want {
				t.Fatalf("%+v", got)
			}
		})
	}
	for _, kind := range []string{"maven-managed-dependency", "maven-bom-import", "maven-plugin", "maven-managed-plugin", "maven-parent"} {
		d := comparisonFixture()
		d.Nodes[1].Facts[0].Name = kind
		if got := reconcileDependencies(d).Comparisons[1]; got.State != "not_direct" {
			t.Fatal(got)
		}
	}
}

func TestWorkLimitMarksTruncated(t *testing.T) {
	d := comparisonFixture()
	d.Nodes[0].Facts = make([]Fact, 635)
	for i := range d.Nodes[0].Facts {
		d.Nodes[0].Facts[i] = comparisonFixture().Nodes[0].Facts[0]
	}
	for i := 1; i < 635; i++ {
		n := d.Nodes[3]
		n.ID = fmt.Sprintf("package-%d", i)
		d.Nodes = append(d.Nodes, n)
		d.Edges = append(d.Edges, NewEdge(EdgeAnalyzedBy, n.ID, d.Nodes[2].ID, ""), NewEdge(EdgePackagedIn, n.ID, d.Nodes[0].ID, "provider_location"))
	}
	got := reconcileDependencies(d)
	if !got.Truncated || got.Coverage.Status != CoveragePartial {
		t.Fatalf("work limit not reported: %+v", got.Coverage)
	}
}
func TestIdentityAmbiguityMissingPURLAndLocations(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Document)
		want   string
	}{{"version conflict", func(d *Document) { d.Nodes[3].Properties["version"] = "2.0" }, "indeterminate"}, {"purl conflict", func(d *Document) {
		d.Nodes[3].Properties["purl"] = "pkg:maven/org.example/lib@2.0"
		d.Nodes[3].Properties["version"] = "2.0"
	}, "indeterminate"}, {"classifier", func(d *Document) { d.Nodes[3].Properties["purl"] += "?classifier=sources" }, "indeterminate"}, {"duplicate", func(d *Document) {
		n := d.Nodes[3]
		n.ID = "duplicate"
		d.Nodes = append(d.Nodes, n)
		for _, e := range append([]Edge{}, d.Edges...) {
			e.From = n.ID
			d.Edges = append(d.Edges, e)
		}
	}, "indeterminate"}, {"no location", func(d *Document) { d.Nodes[3].Paths = []string{"."}; d.Edges = d.Edges[:1] }, "indeterminate"}, {"ambiguous locations", func(d *Document) { d.Nodes[3].Paths = append(d.Nodes[3].Paths, "b/pom.xml") }, "indeterminate"}, {"no purl", func(d *Document) { delete(d.Nodes[3].Properties, "purl") }, "indeterminate"}} {
		t.Run(tc.name, func(t *testing.T) {
			d := comparisonFixture()
			tc.mutate(&d)
			got := reconcileDependencies(d)
			if got.Comparisons[0].State != tc.want {
				t.Fatalf("%+v", got.Comparisons[0])
			}
			if tc.name == "no purl" && got.Comparisons[1].State != "missing_from_report" {
				t.Fatal("missing purl in A affected B")
			}
		})
	}
}

func TestUncertainAttributionAndExplicitMemberCoverage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Document)
	}{
		{"member outside explicit assertion", func(d *Document) { d.Nodes[2].Properties["covered_member_ids"] = `["b/pom.xml"]` }},
		{"withheld location", func(d *Document) {
			d.Nodes[3].Coverage.Reasons = []string{"component_location_withheld_or_unconfined"}
		}},
		{"classifier declaration", func(d *Document) {
			d.Nodes[0].Facts[0].Properties = map[string]string{"maven_classifier": "tests"}
			d.Nodes[1].Facts[0].Properties = map[string]string{"maven_classifier": "tests"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := comparisonFixture()
			tc.mutate(&d)
			got := reconcileDependencies(d)
			if got.Comparisons[0].State != "indeterminate" {
				t.Fatalf("false presence: %+v", got.Comparisons[0])
			}
			if tc.name == "classifier declaration" && got.Comparisons[0].Identity.Classifier != "tests" {
				t.Fatalf("classifier omitted: %+v", got.Comparisons[0].Identity)
			}
			if (tc.name == "withheld location" || tc.name == "classifier declaration") && got.Comparisons[1].State != "indeterminate" {
				t.Fatalf("false absence: %+v", got.Comparisons[1])
			}
		})
	}
}

func TestDeclarationWithoutVersionRetainsIdentity(t *testing.T) {
	d := comparisonFixture()
	d.Nodes[1].Facts[0].Value = "org.example:lib"
	got := reconcileDependencies(d).Comparisons[1]
	if got.Identity.Namespace != "org.example" || got.Identity.Name != "lib" || got.Identity.Version != "" || got.State != "indeterminate" {
		t.Fatalf("versionless declaration: %+v", got)
	}
}
func TestOptionalDeterministicAndBounded(t *testing.T) {
	d := comparisonFixture()
	without := d
	without.ResolutionUnits = nil
	if reconcileDependencies(without) != nil {
		t.Fatal("not optional")
	}
	want := reconcileDependencies(d)
	d.Nodes[0], d.Nodes[1] = d.Nodes[1], d.Nodes[0]
	if !reflect.DeepEqual(want, reconcileDependencies(d)) {
		t.Fatal("node order changed result")
	}
	d = comparisonFixture()
	d.Nodes[0].Facts[0].Value = strings.Repeat("x", maxComparisonBytes)
	got := reconcileDependencies(d)
	if !got.Truncated {
		t.Fatal("output byte bound not enforced")
	}
	raw, _ := json.Marshal(got)
	if len(raw) > maxComparisonBytes {
		t.Fatal("bounded output too large")
	}
}

func TestVersionedExampleAndGeneratedSchema(t *testing.T) {
	schema, err := os.ReadFile("../../schema/map.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	compiler := jsonschema.NewCompiler()
	compiler.LoadURL = func(s string) (io.ReadCloser, error) { return nil, fmt.Errorf("unexpected schema I/O %s", s) }
	if err := compiler.AddResource("https://example.invalid/map.schema.json", bytes.NewReader(schema)); err != nil {
		t.Fatal(err)
	}
	compiled, err := compiler.Compile("https://example.invalid/map.schema.json#/$defs/dependency_reconciliation")
	if err != nil {
		t.Fatal(err)
	}
	example, err := os.ReadFile("../../docs/examples/dependency-reconciliation-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{example, func() []byte { b, _ := json.Marshal(reconcileDependencies(comparisonFixture())); return b }()} {
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		if err := compiled.Validate(v); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnusablePackageIdentityDoesNotEstablishAbsence(t *testing.T) {
	for _, purl := range []string{"unparseable", "pkg:maven/%ZZ/lib@1.0", "pkg:Maven/org.example/lib@1.0", "pkg:maven/org.example/lib@1.0?", "pkg:maven/org.example/lib@1.0?type=jar&&", "pkg:maven/org.example/lib@", "pkg:maven/org.example/lib@1.0%00", "pkg:maven/org.example/lib@1.0?type=jar&type=jar"} {
		t.Run(purl, func(t *testing.T) {
			d := comparisonFixture()
			d.Nodes[3].Properties["purl"] = purl
			d.Nodes[3].Paths = []string{"."}
			d.Edges = d.Edges[:1]
			for _, row := range reconcileDependencies(d).Comparisons {
				if row.State != "indeterminate" {
					t.Errorf("%q: %s %s", purl, row.Member, row.State)
				}
			}
		})
	}
	d := comparisonFixture()
	d.Nodes[3].Properties["purl"] = "pkg:maven/org.other/lib@1.0"
	d.Nodes[3].Paths = []string{"."}
	d.Edges = d.Edges[:1]
	d.Nodes[3].Coverage.Reasons = []string{"conflicting_component_identity"}
	for _, row := range reconcileDependencies(d).Comparisons {
		if row.State != "indeterminate" {
			t.Errorf("conflicting namespace was ignored: %+v", row)
		}
	}
}

func TestMavenClassifierRequiresLiteralAgreement(t *testing.T) {
	for _, tc := range []struct{ classifier, query, want string }{
		{"tests", "classifier=tests", "supported_match"},
		{"tests", "type=jar&classifier=tests", "supported_match"},
		{"tests", "classifier=tests&type=jar", "supported_match"},
		{"tests", "classifier=sources", "indeterminate"},
		{"test${kind}", "classifier=tests", "indeterminate"},
		{"tests", "classifier=tests&classifier=tests", "indeterminate"},
		{"tests", "classifier=tests&repository_url=private", "indeterminate"},
		{"", "classifier=", "indeterminate"},
	} {
		d := comparisonFixture()
		for i := range 2 {
			d.Nodes[i].Facts[0].Properties = map[string]string{"maven_classifier": tc.classifier}
		}
		d.Nodes[3].Properties["purl"] += "?" + tc.query
		got := reconcileDependencies(d).Comparisons
		if got[0].State != tc.want || got[1].State != "indeterminate" {
			t.Errorf("classifier %q query %q: %s, %s", tc.classifier, tc.query, got[0].State, got[1].State)
		}
	}
}

func TestScopedUncomparablePackages(t *testing.T) {
	for _, tc := range []struct {
		name           string
		paths, reasons []string
		a, b           string
	}{
		{"A only", []string{"a/deps/lib.jar"}, nil, "indeterminate", "missing_from_report"},
		{"both", []string{"a/lib.jar", "b/lib.jar"}, nil, "indeterminate", "indeterminate"},
		{"outside", []string{"libs/vendor.jar"}, []string{"component_unassigned"}, "missing_from_report", "missing_from_report"},
		{"withheld", []string{"libs/vendor.jar"}, []string{"component_location_withheld_or_unconfined"}, "indeterminate", "indeterminate"},
		{"unknown", []string{"."}, nil, "indeterminate", "indeterminate"},
		{"contradictory", []string{"b/file.jar"}, []string{"conflicting_component_identity"}, "missing_from_report", "indeterminate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := comparisonFixture()
			d.Nodes[3].Properties = map[string]string{"package_type": "java-archive"}
			d.Nodes[3].Paths = tc.paths
			d.Nodes[3].Coverage.Reasons = tc.reasons
			d.Edges = d.Edges[:1]
			rows := reconcileDependencies(d).Comparisons
			if rows[0].State != tc.a || rows[1].State != tc.b {
				t.Fatal(rows)
			}
		})
	}
}

func TestSharedOccurrenceNeedsAllOwnerEdges(t *testing.T) {
	d := comparisonFixture()
	d.Nodes[3].Paths = []string{"a/pom.xml", "b/pom.xml"}
	d.Edges = append(d.Edges, NewEdge(EdgePackagedIn, d.Nodes[3].ID, d.Nodes[1].ID, "declared_requirement:maven:org.example:lib"))
	for _, row := range reconcileDependencies(d).Comparisons {
		if row.State != "supported_match" || len(row.PackageIDs) != 1 {
			t.Fatal(row)
		}
	}
	d.Nodes[3].Paths = append(d.Nodes[3].Paths, "outside/lib.jar")
	for _, row := range reconcileDependencies(d).Comparisons {
		if row.State != "supported_match" || len(row.PackageIDs) != 1 {
			t.Fatal(row)
		}
	}
	// Removing a real owner's edge still invalidates the attribution.
	d.Edges = d.Edges[:2]
	for _, row := range reconcileDependencies(d).Comparisons {
		if row.State != "indeterminate" {
			t.Fatal(row)
		}
	}
}

func TestSameVariantConflictsRemainIndeterminate(t *testing.T) {
	for _, tc := range []struct{ query, version, want string }{
		{"?classifier=other", "1.0", "supported_match"},
		{"?type=war", "2.0", "supported_match"},
		{"?classifier=tests", "1.0", "indeterminate"},
		{"?classifier=tests", "2.0", "indeterminate"},
		{"", "1.0", "indeterminate"},
	} {
		d := comparisonFixture()
		d.Nodes[0].Facts[0].Properties = map[string]string{"maven_classifier": "tests"}
		d.Nodes[3].Properties["purl"] += "?classifier=tests"
		extra := NewNode(NodePackage, []string{"a/pom.xml"}, "extra")
		extra.Properties = map[string]string{"purl": "pkg:maven/org.example/lib@" + tc.version + tc.query, "version": tc.version}
		d.Nodes = append(d.Nodes, extra)
		d.Edges = append(d.Edges, NewEdge(EdgePackagedIn, extra.ID, d.Nodes[0].ID, "provider_location"), NewEdge(EdgeAnalyzedBy, extra.ID, d.Nodes[2].ID, ""))
		got := reconcileDependencies(d).Comparisons[0]
		if got.State != tc.want {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
}

func TestExternalOccurrencesAndUncertainLocations(t *testing.T) {
	for _, tc := range []struct {
		name               string
		reasons            []string
		ambiguous, claimed bool
	}{
		{"unowned", []string{"component_unassigned"}, false, false},
		{"ambiguous root", nil, true, false},
		{"contradictory edge", nil, false, true},
		{"contradictory edge and identity", []string{"conflicting_component_identity"}, false, true},
		{"withheld path", []string{"component_location_withheld_or_unconfined"}, false, false},
		{"truncated", []string{"attachment_record_limit_reached"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := comparisonFixture()
			extra := NewNode(NodePackage, []string{".", "third_party/lib.jar"}, "archive")
			extra.Properties = d.Nodes[3].Properties
			extra.Coverage.Reasons = tc.reasons
			d.Nodes = append(d.Nodes, extra)
			d.Edges = append(d.Edges, NewEdge(EdgeAnalyzedBy, extra.ID, d.Nodes[2].ID, ""))
			if tc.ambiguous {
				for i := range 2 {
					d.Nodes[i].Paths = append(d.Nodes[i].Paths, "third_party")
				}
			}
			if tc.claimed {
				d.Edges = append(d.Edges, NewEdge(EdgePackagedIn, extra.ID, d.Nodes[0].ID, "provider_location"))
			}
			rows := reconcileDependencies(d).Comparisons
			if tc.name == "unowned" {
				if rows[0].State != "supported_match" || !reflect.DeepEqual(rows[0].PackageIDs, []string{d.Nodes[3].ID}) || rows[1].State != "missing_from_report" {
					t.Fatal(rows)
				}
			} else if rows[0].State != "indeterminate" || rows[1].State != "indeterminate" {
				t.Fatal(rows)
			}
		})
	}
}
