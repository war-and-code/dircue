package dircuemap_test

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestReconcileErrorIdentity(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	good := cyclone(lib, "")
	for _, tc := range []struct {
		name, kind, data string
		want             error
	}{
		{"format", "cyclonedx-json", "{SECRET", dircuemap.ErrInvalidReportFormat},
		{"version", "cyclonedx-json", `{"bomFormat":"CycloneDX","specVersion":"SECRET","components":[]}`, dircuemap.ErrUnsupportedReportVersion},
		{"syft", "syft-json", `{"descriptor":{"name":"syft"},"schema":{"version":"17.0.0"},"artifacts":[]}`, dircuemap.ErrUnsupportedReportVersion},
		{"kind", "SECRET", "{}", dircuemap.ErrInvalidReportFormat},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := dircuemap.ReportAttachment{Kind: tc.kind, Data: []byte(tc.data)}
			_, err := dircuemap.Reconcile(s, []dircuemap.ReportAttachment{good, bad}, dircuemap.ReconcileOptions{})
			if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), "attachment[1] sha256="+evidenceHash(bad.Data)) || strings.Contains(err.Error(), "SECRET") {
				t.Fatalf("unsafe or unidentified failure %v", err)
			}
			if tc.want == dircuemap.ErrUnsupportedReportVersion && (!strings.Contains(err.Error(), "1.7") || !strings.Contains(err.Error(), "16.x")) {
				t.Fatal(err)
			}
		})
	}
	if _, err := dircuemap.ParseReportBindings([]byte("{}")); !errors.Is(err, dircuemap.ErrInvalidReportBinding) {
		t.Fatal(err)
	}
	b := bind(s, good, "SECRET")
	if _, err := dircuemap.Reconcile(s, []dircuemap.ReportAttachment{good}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{b}}); !errors.Is(err, dircuemap.ErrInvalidReportBinding) || strings.Contains(err.Error(), "SECRET") {
		t.Fatal(err)
	}
	if _, err := dircuemap.Reconcile(s, []dircuemap.ReportAttachment{good}, dircuemap.ReconcileOptions{Limits: dircuemap.ReconcileLimits{OutputBytes: 1}}); !errors.Is(err, dircuemap.ErrReportTooLarge) {
		t.Fatal(err)
	}
}

func TestReconcileRangeEvidence(t *testing.T) {
	for _, tc := range []struct{ name, member, manifest, purl string }{
		{"npm", "package.json", `{"name":"app","version":"1.0.0","dependencies":{"lib":"^1.0.0"}}`, "npm/lib@1.0.0"},
		{"cargo", "Cargo.toml", "[package]\nname='app'\nversion='1.0.0'\n[dependencies]\nlib='1.0.0'\n", "cargo/lib@1.0.0"},
		{"python", "requirements.txt", "lib>=1.0.0\n", "pypi/lib@1.0.0"},
		{"maven", "pom.xml", strings.Replace(fixturePOM, "<artifactId>lib</artifactId><version>1</version>", "<artifactId>lib</artifactId>", 1), "maven/org.example/lib@1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := saveFixture(t, map[string]string{tc.member: tc.manifest}, snapshotOptions())
			pkg := `{"type":"library","name":"lib","bom-ref":"l","purl":"pkg:` + tc.purl + `"}`
			for _, check := range []struct{ components, extra, presence, edge, status string }{
				{"", "", "absent", "unknown", "missing_from_report"},
				{pkg, rootMetadata + `,"dependencies":[{"ref":"r","dependsOn":["l"]},{"ref":"l"}]`, "present", "direct", "indeterminate"},
				{pkg + `,{"type":"library","name":"mid","bom-ref":"m","purl":"pkg:npm/mid@1"}`, rootMetadata + `,"dependencies":[{"ref":"r","dependsOn":["m"]},{"ref":"m","dependsOn":["l"]},{"ref":"l"}]`, "present", "transitive_only", "indeterminate"},
			} {
				a := cyclone(check.components, check.extra)
				out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, tc.member)}})
				rows := out.Reports[0].Comparisons
				if len(rows) != 1 || rows[0].Presence != check.presence || rows[0].DirectEdge != check.edge || rows[0].Status != check.status || check.presence == "present" && rows[0].Attribution != "attributed" {
					t.Errorf("want %s/%s: %+v reasons %v", check.presence, check.edge, rows, out.Reasons)
				}
			}
		})
	}
}

func TestReconcileGraphByEcosystem(t *testing.T) {
	data, err := os.ReadFile("../tests/syft-oracle/fixtures/multi.syft.json")
	if err != nil {
		t.Fatal(err)
	}
	const py = "backend/requirements.txt"
	const node = "frontend/package.json"
	s := saveFixture(t, map[string]string{py: "requests==2.31.0\ncertifi==2024.2.2\n", node: `{"name":"frontend","version":"1.0.0","dependencies":{"chalk":"5.3.0"}}`}, snapshotOptions())
	a := dircuemap.ReportAttachment{Kind: "syft-json", Data: data}
	out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, py), bind(s, a, node)}})
	rows := out.Reports[0].Comparisons
	if len(rows) != 3 {
		t.Fatal(rows)
	}
	for _, row := range rows {
		if row.MemberID == py && (row.Status != "supported_match" || row.DirectEdge != "unknown") || row.MemberID == node && row.Status == "supported_match" && row.DirectEdge != "direct" {
			t.Errorf("%+v", row)
		}
	}
}

func TestReconcileDirectVersionPriority(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	other := strings.NewReplacer(`"l"`, `"v2"`, "@1", "@2").Replace(lib)
	for _, versions := range []string{lib + "," + other, other + "," + lib} {
		for _, tc := range []struct{ refs, status string }{
			{`"l"`, "supported_match"}, {`"l","v2"`, "indeterminate"}, {`"v2"`, "version_conflict"},
		} {
			a := cyclone(versions, rootMetadata+`,"dependencies":[{"ref":"r","dependsOn":[`+tc.refs+`]},{"ref":"l","dependsOn":["v2"]},{"ref":"v2"}]`)
			r := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "pom.xml")}}).Reports[0].Comparisons[0]
			if r.Status != tc.status || r.DirectEdge != "direct" || !slices.Equal(r.Components, []int{1, 2}) {
				t.Errorf("want %s: %+v", tc.status, r)
			}
		}
	}
}

func TestReconcileInventoryQualifications(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	for _, tc := range []struct{ component, extra, status string }{
		{`{"type":"file","name":"README"}`, "", "missing_from_report"},
		{`{"type":"library","name":"unknown"}`, "", "indeterminate"},
		{strings.TrimSuffix(lib, "}") + `,"scope":"excluded"}`, "", "indeterminate"},
		{strings.TrimSuffix(lib, "}") + `,"scope":"required"}`, "", "supported_match"},
	} {
		a := cyclone(tc.component, tc.extra)
		b := bind(s, a, "pom.xml")
		b.Scope = "runtime"
		out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{b}})
		r := out.Reports[0]
		if out.SchemaVersion != dircuemap.ReconciliationSchemaVersion || r.Comparisons[0].Status != tc.status {
			t.Errorf("want %s: %+v", tc.status, r)
		}
		if strings.Contains(tc.component, "excluded") && (r.Components[0].Scope != "excluded" || r.Comparisons[0].Reason != "component_excluded_from_runtime") {
			t.Error(r)
		}
	}
}
func TestSyftNonPackageAbsence(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	a := dircuemap.ReportAttachment{Kind: "syft-json", Data: []byte(`{"descriptor":{"name":"syft"},"schema":{"version":"16.1.10"},"artifacts":[{"id":"x","type":"file","name":"NOTICE"}]}`)}
	r := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "pom.xml")}}).Reports[0]
	if r.OpaqueNodes != 1 || r.ComponentsMissingPURL != 1 || r.Comparisons[0].Status != "missing_from_report" {
		t.Fatal(r)
	}
}

func TestReconcileRootEdgeLoss(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	other := strings.NewReplacer(`"l"`, `"v2"`, "@1", "@2").Replace(lib)
	for _, tc := range []struct{ name, edges, status string }{
		{"matching_first", `{"ref":"r","dependsOn":["l","v2"]},{"ref":"l"}`, "indeterminate"},
		{"conflicting_first", `{"ref":"r","dependsOn":["v2","l"]},{"ref":"l"}`, "indeterminate"},
		{"different_parent", `{"ref":"r","dependsOn":["l"]},{"ref":"l","dependsOn":["v2"]}`, "supported_match"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := cyclone(lib+","+other, rootMetadata+`,"dependencies":[`+tc.edges+`,{"ref":"v2"}]`)
			out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "pom.xml")}, Limits: dircuemap.ReconcileLimits{Edges: 1}})
			row := out.Reports[0].Comparisons[0]
			if row.Status != tc.status || row.DirectEdge != "direct" || row.Presence != "present" || tc.status == "indeterminate" && (row.ObservedVersion != "" || row.Reason != "incomplete_report_evidence") {
				t.Fatalf("%+v", row)
			}
		})
	}
}

func TestReconcileVersionlessComponentAttribution(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	a := cyclone(strings.Replace(lib, "@1", "", 1), rootMetadata+`,"dependencies":[{"ref":"r","dependsOn":["l"]},{"ref":"l"}]`)
	row := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "pom.xml")}}).Reports[0].Comparisons[0]
	if row.Status != "indeterminate" || row.Presence != "present" || row.DirectEdge != "direct" || row.Attribution != "attributed" || row.Reason != "version_comparison_unresolved" {
		t.Fatalf("%+v", row)
	}
}

func TestReportBindingLimitIdentity(t *testing.T) {
	rows := make([]dircuemap.ReportBinding, dircuemap.MaxReportBindings+1)
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	_, apiErr := dircuemap.Reconcile(s, []dircuemap.ReportAttachment{cyclone(lib, "")}, dircuemap.ReconcileOptions{Bindings: rows})
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, dircuemap.ErrInvalidReportBinding) || !errors.Is(err, dircuemap.ErrReportTooLarge) {
			t.Errorf("lost size or binding error: %v", err)
		}
	}
	check(apiErr)
	for _, data := range [][]byte{
		snapshotBytes(t, rows),
		[]byte(strings.Repeat(" ", dircuemap.MaxBindingsBytes+1)),
		[]byte(strings.Repeat("[", 66) + "0" + strings.Repeat("]", 66)),
	} {
		_, err := dircuemap.ParseReportBindings(data)
		check(err)
	}
}
