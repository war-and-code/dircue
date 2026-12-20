package reconciliation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/war-and-code/dircue/internal/jsonschema"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/pkg/mapdoc"
)

func fixture() mapdoc.Document {
	d := mapdoc.Document{ResolutionUnits: &mapdoc.ResolutionReport{InventoryComplete: true, Units: []mapdoc.ResolutionUnit{{ID: "maven:pom.xml", Ecosystem: "maven", Members: []string{"a/pom.xml", "b/pom.xml"}, Coverage: mapdoc.ResolutionCoverage{LocalMembership: "complete", LocalInputs: "complete", ExternalInputs: "unknown"}}}}}
	for _, m := range []string{"a", "b"} {
		c := mapdoc.NewNode(mapdoc.NodeComponent, []string{m, m + "/pom.xml"}, "maven")
		c.Properties = map[string]string{"root": m}
		c.Facts = []mapdoc.Fact{{Kind: "declared_requirement", Name: "maven-dependency", Value: "org.example:lib:1.0", State: "declared", Coverage: mapdoc.Coverage{Status: mapdoc.CoverageComplete}, Evidence: []mapdoc.Evidence{{Path: m + "/pom.xml", Basis: mapdoc.BasisDeclaredConfig, SourceKind: mapdoc.SourceConfiguration, Rule: &mapdoc.Producer{ID: "componentmap", Version: "1"}}}}}
		d.Nodes = append(d.Nodes, c)
	}
	tool := mapdoc.NewNode(mapdoc.NodeToolRun, []string{"."}, "syft:attachment:0")
	tool.Properties = map[string]string{"tool": "syft", "binding": "verified", "report_kind": "syft-json", "package_scope": "all", "report_coverage": "complete", "covered_member_ids": `["a/pom.xml","b/pom.xml"]`}
	d.Nodes = append(d.Nodes, tool)
	p := mapdoc.NewNode(mapdoc.NodePackage, []string{"a/pom.xml"}, "lib:1")
	p.Properties = map[string]string{"purl": "pkg:maven/org.example/lib@1.0", "version": "1.0"}
	d.Nodes = append(d.Nodes, p)
	d.Edges = []mapdoc.Edge{mapdoc.NewEdge(mapdoc.EdgeAnalyzedBy, p.ID, tool.ID, ""), mapdoc.NewEdge(mapdoc.EdgePackagedIn, p.ID, d.Nodes[0].ID, "provider_location")}
	return d
}
func TestMemberAttributionAndReportIsolation(t *testing.T) {
	d := fixture()
	got := Build(d)
	if len(got.Comparisons) != 2 || got.Comparisons[0].State != "supported_match" || got.Comparisons[1].State != "missing_from_report" {
		t.Fatalf("%+v", got)
	}
	if got.Comparisons[0].Member != "a/pom.xml" || len(got.Comparisons[0].PackageIDs) != 1 || len(got.Comparisons[0].Declaration.Evidence) != 1 {
		t.Fatal("missing provenance")
	}
	// A report covering only A says nothing about B, even within one reactor.
	d.Nodes[2].Properties["covered_member_ids"] = `["a/pom.xml"]`
	got = Build(d)
	if got.Comparisons[1].State != "indeterminate" {
		t.Fatal(got)
	}
	other := d.Nodes[2]
	other.ID = "second-report"
	other.Properties = map[string]string{"tool": "syft", "binding": "verified", "report_kind": "cyclonedx-json", "package_scope": "all", "report_coverage": "complete", "covered_member_ids": `["b/pom.xml"]`}
	d.Nodes = append(d.Nodes, other)
	got = Build(d)
	for _, c := range got.Comparisons {
		if c.ReportID == other.ID && c.Member == "b/pom.xml" && c.State != "missing_from_report" {
			t.Fatal("cross report match")
		}
	}
}
func TestAbsenceRequiresEveryCoveragePrecondition(t *testing.T) {
	for _, tc := range []struct{ name, key, value string }{{"unverified", "binding", "unknown"}, {"asserted", "binding", "caller_asserted"}, {"mismatch", "binding", "mismatch"}, {"partial", "report_coverage", "partial"}, {"scope", "package_scope", "unknown"}, {"member", "covered_member_ids", `["a/pom.xml"]`}} {
		t.Run(tc.name, func(t *testing.T) {
			d := fixture()
			d.Nodes[2].Properties[tc.key] = tc.value
			got := Build(d)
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
	}{{"runtime test", map[string]string{"maven_scope": "test"}, "declared", "", "scope_excluded"}, {"provided", map[string]string{"maven_scope": "provided"}, "declared", "", "scope_excluded"}, {"optional", map[string]string{"maven_optional": "true"}, "declared", "", "indeterminate"}, {"profile", nil, "conditional", "profile=x", "indeterminate"}, {"property", nil, "unresolved", "", "indeterminate"}, {"empty scope", map[string]string{"maven_scope": ""}, "declared", "", "indeterminate"}} {
		t.Run(tc.name, func(t *testing.T) {
			d := fixture()
			d.Nodes[2].Properties["package_scope"] = "runtime"
			f := &d.Nodes[1].Facts[0]
			f.Properties, f.State, f.Condition = tc.properties, tc.state, tc.condition
			if got := Build(d).Comparisons[1]; got.State != tc.want {
				t.Fatalf("%+v", got)
			}
		})
	}
	for _, kind := range []string{"maven-managed-dependency", "maven-bom-import", "maven-plugin", "maven-managed-plugin", "maven-parent"} {
		d := fixture()
		d.Nodes[1].Facts[0].Name = kind
		if got := Build(d).Comparisons[1]; got.State != "not_direct" {
			t.Fatal(got)
		}
	}
}

func TestWorkLimitMarksTruncated(t *testing.T) {
	d := fixture()
	d.Nodes[0].Facts = make([]mapdoc.Fact, 635)
	for i := range d.Nodes[0].Facts {
		d.Nodes[0].Facts[i] = fixture().Nodes[0].Facts[0]
	}
	for i := 1; i < 635; i++ {
		n := d.Nodes[3]
		n.ID = fmt.Sprintf("package-%d", i)
		d.Nodes = append(d.Nodes, n)
		d.Edges = append(d.Edges, mapdoc.NewEdge(mapdoc.EdgeAnalyzedBy, n.ID, d.Nodes[2].ID, ""), mapdoc.NewEdge(mapdoc.EdgePackagedIn, n.ID, d.Nodes[0].ID, "provider_location"))
	}
	got := Build(d)
	if !got.Truncated || got.Coverage.Status != mapdoc.CoveragePartial {
		t.Fatalf("work limit not reported: %+v", got.Coverage)
	}
}
func TestIdentityAmbiguityMissingPURLAndLocations(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*mapdoc.Document)
		want   string
	}{{"version conflict", func(d *mapdoc.Document) { d.Nodes[3].Properties["version"] = "2.0" }, "indeterminate"}, {"purl conflict", func(d *mapdoc.Document) {
		d.Nodes[3].Properties["purl"] = "pkg:maven/org.example/lib@2.0"
		d.Nodes[3].Properties["version"] = "2.0"
	}, "indeterminate"}, {"classifier", func(d *mapdoc.Document) { d.Nodes[3].Properties["purl"] += "?classifier=sources" }, "indeterminate"}, {"duplicate", func(d *mapdoc.Document) {
		n := d.Nodes[3]
		n.ID = "duplicate"
		d.Nodes = append(d.Nodes, n)
		for _, e := range append([]mapdoc.Edge{}, d.Edges...) {
			e.From = n.ID
			d.Edges = append(d.Edges, e)
		}
	}, "indeterminate"}, {"no location", func(d *mapdoc.Document) { d.Nodes[3].Paths = []string{"."}; d.Edges = d.Edges[:1] }, "indeterminate"}, {"ambiguous locations", func(d *mapdoc.Document) { d.Nodes[3].Paths = append(d.Nodes[3].Paths, "b/pom.xml") }, "indeterminate"}, {"no purl", func(d *mapdoc.Document) { delete(d.Nodes[3].Properties, "purl") }, "indeterminate"}} {
		t.Run(tc.name, func(t *testing.T) {
			d := fixture()
			tc.mutate(&d)
			got := Build(d)
			if got.Comparisons[0].State != tc.want {
				t.Fatalf("%+v", got.Comparisons[0])
			}
			if tc.name == "no purl" && got.Comparisons[1].State != "indeterminate" {
				t.Fatal("missing purl falsely proved absence")
			}
		})
	}
}

func TestUncertainAttributionAndExplicitMemberCoverage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*mapdoc.Document)
	}{
		{"member outside explicit assertion", func(d *mapdoc.Document) { d.Nodes[2].Properties["covered_member_ids"] = `["b/pom.xml"]` }},
		{"withheld location", func(d *mapdoc.Document) {
			d.Nodes[3].Coverage.Reasons = []string{"component_location_withheld_or_unconfined"}
		}},
		{"classifier declaration", func(d *mapdoc.Document) {
			d.Nodes[0].Facts[0].Properties = map[string]string{"maven_classifier": "tests"}
			d.Nodes[1].Facts[0].Properties = map[string]string{"maven_classifier": "tests"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := fixture()
			tc.mutate(&d)
			got := Build(d)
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
	d := fixture()
	d.Nodes[1].Facts[0].Value = "org.example:lib"
	got := Build(d).Comparisons[1]
	if got.Identity.Namespace != "org.example" || got.Identity.Name != "lib" || got.Identity.Version != "" || got.State != "indeterminate" {
		t.Fatalf("versionless declaration: %+v", got)
	}
}
func TestOptionalDeterministicAndBounded(t *testing.T) {
	d := fixture()
	without := d
	without.ResolutionUnits = nil
	if Build(without) != nil {
		t.Fatal("not optional")
	}
	want := Build(d)
	d.Nodes[0], d.Nodes[1] = d.Nodes[1], d.Nodes[0]
	if !reflect.DeepEqual(want, Build(d)) {
		t.Fatal("node order changed result")
	}
	d = fixture()
	d.Nodes[0].Facts[0].Value = strings.Repeat("x", MaxOutputBytes)
	got := Build(d)
	if !got.Truncated {
		t.Fatal("output byte bound not enforced")
	}
	raw, _ := json.Marshal(got)
	if len(raw) > MaxOutputBytes {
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
	for _, raw := range [][]byte{example, func() []byte { b, _ := json.Marshal(Build(fixture())); return b }()} {
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		if err := compiled.Validate(v); err != nil {
			t.Fatal(err)
		}
	}
}
