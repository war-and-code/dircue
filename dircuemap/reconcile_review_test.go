package dircuemap_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestReconcileRespectsRootBoundaries(t *testing.T) {
	s := saveFixture(t, map[string]string{"a/pom.xml": fixturePOM, "b/pom.xml": fixturePOM}, snapshotOptions())
	const app = `{"type":"application","name":"app","purl":"pkg:maven/g/app@1","bom-ref":"r","evidence":{"occurrences":[{"location":"a/pom.xml"}]}}`
	const direct = `,"dependencies":[{"ref":"r","dependsOn":["l"]},{"ref":"l","dependsOn":[]}]`
	const disconnected = `,"dependencies":[{"ref":"r","dependsOn":[]},{"ref":"l","dependsOn":[]}]`
	located := func(member string) string {
		return strings.TrimSuffix(lib, "}") + `,"evidence":{"occurrences":[{"location":"` + member + `/pom.xml"}]}}`
	}
	for _, tc := range []struct {
		name, components, extra, ref, edge string
	}{
		{"root_is_not_its_own_package", lib, "", "l", "unknown"},
		{"observed_disconnected", app + "," + located("a"), disconnected, "", "unreachable"},
		{"observed_missing_adjacency", app + "," + located("a"), `,"dependencies":[{"ref":"l","dependsOn":[]}]`, "", "unknown"},
		{"sibling_occurrence", located("b"), rootMetadata + direct, "", "unknown"},
		{"bound_disconnected", located("a"), rootMetadata + disconnected, "", "unreachable"},
		{"root_conflict", app + "," + lib, direct, "r", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := cyclone(tc.components, tc.extra)
			member := "a/pom.xml"
			index := 0
			if tc.name == "root_conflict" {
				member = "b/pom.xml"
				index = 1
			}
			b := bind(s, a, member)
			if tc.ref != "" {
				b.RootRefSHA256 = evidenceHash([]byte(tc.ref))
			}
			r := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{b}}).Reports[0]
			row := r.Comparisons[index]
			if row.Status != "indeterminate" || row.DirectEdge != tc.edge {
				t.Fatalf("misleading evidence: %+v", row)
			}
			if tc.name == "sibling_occurrence" && (r.Ambiguous == 0 || r.AttributionCoverage != "partial") {
				t.Fatal("contradictory path hidden")
			}
		})
	}
	a := cyclone(lib, rootMetadata+direct)
	x, y := bind(s, a, "a/pom.xml"), bind(s, a, "b/pom.xml")
	x.RootRefSHA256 = evidenceHash([]byte("r"))
	y.RootRefSHA256 = x.RootRefSHA256
	if _, err := dircuemap.Reconcile(s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{x, y}}); err == nil {
		t.Fatal("a single report root claimed incompatible members")
	}
}

func TestReconcileExactVisitBudget(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	a := cyclone(lib, rootMetadata+`,"dependencies":[{"ref":"r","dependsOn":["l"]}]`)
	opts := dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "pom.xml")}, Limits: dircuemap.ReconcileLimits{Visits: 3}}
	r := reconcile(t, s, []dircuemap.ReportAttachment{a}, opts).Reports[0]
	if r.OmittedTraversals != 0 || slices.Contains(r.Reasons, "visit_limit_reached") || r.GraphCoverage != "partial" || r.Comparisons[0].Status != "supported_match" {
		t.Fatalf("missing leaf adjacency is not budget exhaustion: %+v", r)
	}
}

func TestReconcileVersionDisagreement(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	var reports []dircuemap.ReportAttachment
	var opts dircuemap.ReconcileOptions
	for _, v := range []string{"2", "3"} {
		a := cyclone(strings.Replace(lib, "@1", "@"+v, 1), "")
		reports = append(reports, a)
		opts.Bindings = append(opts.Bindings, bind(s, a, "pom.xml"))
	}
	out := reconcile(t, s, reports, opts)
	if out.Summary.Disagreements != 1 || out.Summary.Conflicts != 2 {
		t.Fatalf("two disagreeing report versions: %+v", out.Summary)
	}
	for _, r := range out.Reports {
		if r.Comparisons[0].ObservedVersion != r.Components[0].Version {
			t.Fatal("observed version lost")
		}
	}
	opts.Limits.Rows = 7
	out = reconcile(t, s, reports, opts)
	if len(out.Summary.Units) != 1 || out.OmittedRows == 0 || out.Coverage != "partial" {
		t.Fatalf("unexpected summary: %+v", out.Summary)
	}
	for _, r := range out.Reports {
		if len(r.Comparisons) != 1 || len(r.Bindings) != 1 {
			t.Fatal("graph detail displaced a comparison or binding")
		}
	}
}

func TestReconcileUnknownAdapter(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	var doc dircuemap.SnapshotReport
	if err := json.Unmarshal(s, &doc); err != nil {
		t.Fatal(err)
	}
	doc.Map.ResolutionUnits.Units[0].AdapterVersion = "maven-local-inputs-v900"
	s = snapshotBytes(t, doc)
	for _, a := range []dircuemap.ReportAttachment{cyclone("", ""), cyclone(lib, "")} {
		out := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "pom.xml")}})
		if out.Coverage != "partial" || !slices.Contains(out.Reasons, "incompatible_resolution_adapter") || out.Summary.Missing+out.Summary.UniqueMatches != 0 {
			t.Fatalf("trusted unsupported adapter: %+v", out)
		}
	}
}

func TestReconcileVerifiesTargetAssociation(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM, "loose.jar": "bytes"}, snapshotOptions())
	doc, err := dircuemap.ReadSnapshot(s)
	if err != nil {
		t.Fatal(err)
	}
	var manifest, loose *dircuemap.Target
	for i := range doc.Targets.Entries {
		e := &doc.Targets.Entries[i]
		switch e.Path {
		case "pom.xml":
			manifest = e
		case "loose.jar":
			loose = e
		}
	}
	if manifest == nil || loose == nil {
		t.Fatal("missing fixture targets")
	}
	a := cyclone("", "")
	run := func(target string) error {
		b := bind(s, a, "pom.xml")
		b.TargetID = target
		_, err := dircuemap.Reconcile(s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{b}})
		return err
	}
	if err := run(manifest.ID); err != nil {
		t.Fatal(err)
	}
	loose.Associations = slices.Clone(manifest.Associations)
	s = snapshotBytes(t, doc)
	if err := run(loose.ID); err == nil {
		t.Fatal("unrelated JAR accepted copied manifest association")
	}
}

func TestReconcileEquivalentPythonVersions(t *testing.T) {
	s := saveFixture(t, map[string]string{"requirements.txt": "example==1.0\n"}, snapshotOptions())
	var reports []dircuemap.ReportAttachment
	var opts dircuemap.ReconcileOptions
	for _, v := range []string{"1.0", "1.0.0"} {
		a := cyclone(`{"type":"library","name":"example","purl":"pkg:pypi/example@`+v+`"}`, "")
		reports = append(reports, a)
		opts.Bindings = append(opts.Bindings, bind(s, a, "requirements.txt"))
	}
	out := reconcile(t, s, reports, opts)
	if out.Summary.Disagreements != 0 || out.Summary.UniqueMatches != 1 {
		t.Fatalf("equivalent versions: %+v", out.Summary)
	}
}
