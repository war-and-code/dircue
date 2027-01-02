package dircuemap_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/schema"
)

func TestReconcileOccurrenceNeedsDirectEdgeInGraph(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	const parent = `{"type":"library","name":"parent","purl":"pkg:maven/g/parent@1","bom-ref":"p"}`
	const edges = `,"dependencies":[{"ref":"p","dependsOn":["l"]},{"ref":"l","dependsOn":[]}]`
	located := strings.TrimSuffix(lib, "}") + `,"evidence":{"occurrences":[{"location":"pom.xml"}]}}`
	for _, tc := range []struct{ name, extra, status string }{
		{"flat", "", "supported_match"},
		{"unknown_root", edges, "indeterminate"},
		{"other_root", rootMetadata + edges, "indeterminate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := cyclone(parent+","+located, tc.extra)
			r := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "pom.xml")}}).Reports[0]
			row := r.Comparisons[0]
			if row.Status != tc.status || row.Presence != "present" || row.Attribution != "attributed" || row.DirectEdge != "unknown" {
				t.Fatalf("lost distinction between presence and relationship: %+v", row)
			}
			if tc.name == "unknown_root" && (!slices.Contains(r.Reasons, "graph_root_unknown") || r.GraphCoverage != "partial") {
				t.Fatalf("missing graph qualification: %v", r.Reasons)
			}
		})
	}
}

func TestReconcileManifestTargetOccurrences(t *testing.T) {
	const member = "a/pom.xml"
	const sibling = "b/pom.xml"
	const jar = "a/local.jar"
	const system = `<dependency><groupId>local</groupId><artifactId>helper</artifactId><version>1</version><scope>system</scope><systemPath>${basedir}/local.jar</systemPath></dependency>`
	pom := strings.Replace(fixturePOM, "</dependencies>", system+"</dependencies>", 1)
	s := saveFixture(t, map[string]string{member: pom, sibling: fixturePOM, jar: "opaque"}, snapshotOptions())
	doc, err := dircuemap.ReadSnapshot(s)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, e := range doc.Targets.Entries {
		ids[e.Path] = e.ID
	}
	for _, p := range []string{member, sibling, jar} {
		if ids[p] == "" {
			t.Fatalf("missing target %s", p)
		}
	}
	contextDigest := evidenceHash([]byte("generation settings"))
	doc.Contexts = []dircuemap.GenerationContext{{Kind: "target", ID: ids[member], Scope: "all", SHA256: contextDigest}}
	s = snapshotBytes(t, doc)
	located := strings.TrimSuffix(lib, "}") + `,"evidence":{"occurrences":[{"location":"a/pom.xml"}]}}`
	const app = `{"type":"application","name":"app","purl":"pkg:maven/g/app@1","bom-ref":"root","evidence":{"occurrences":[{"location":"a/pom.xml"}]}}`
	const edges = `,"dependencies":[{"ref":"root","dependsOn":["l"]},{"ref":"l","dependsOn":[]}]`
	for _, tc := range []struct {
		name, target       string
		graph, sole, multi bool
		want, edge         string
	}{
		{"plain", "", false, false, false, "supported_match", "unknown"},
		{"manifest", member, false, false, false, "supported_match", "unknown"},
		{"manifest_root", member, true, false, false, "supported_match", "direct"},
		{"related_jar", jar, false, false, false, "indeterminate", "unknown"},
		{"sole_related_jar", jar, false, true, false, "indeterminate", "unknown"},
		{"different_configurations", member, false, false, true, "indeterminate", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := cyclone(located, "")
			if tc.graph {
				a = cyclone(app+","+lib, edges)
			}
			b := bind(s, a, member)
			b.TargetID = ids[tc.target]
			if tc.target == member {
				b.ContextSHA256 = contextDigest
			}
			bindings := []dircuemap.ReportBinding{b}
			if !tc.sole {
				other := bind(s, a, sibling)
				other.TargetID = ids[sibling]
				bindings = append(bindings, other)
			}
			if tc.multi {
				b.Scope = "runtime"
				bindings = append(bindings, b)
			}
			r := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: bindings}).Reports[0]
			checked := 0
			for _, row := range r.Comparisons {
				if row.Key != "org.example:lib" {
					continue
				}
				if row.MemberID == sibling {
					if row.Status != "indeterminate" {
						t.Fatalf("sibling claimed occurrence: %+v", row)
					}
					continue
				}
				checked++
				if row.Status != tc.want || row.DirectEdge != tc.edge || row.TargetID != b.TargetID || (row.Attribution == "attributed") != (tc.want == "supported_match") {
					t.Fatalf("incorrect target isolation: %+v", row)
				}
			}
			if checked == 0 || tc.multi && checked != 2 {
				t.Fatalf("missing declaration rows: %+v", r.Comparisons)
			}
		})
	}
}

func TestReconcileDistinctUnattributedSample(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	reports := []dircuemap.ReportAttachment{cyclone(lib, ""), cyclone(lib, rootMetadata)}
	r := reconcile(t, s, reports, dircuemap.ReconcileOptions{})
	if !slices.Equal(r.Summary.UnattributedSample, []string{"pkg:maven/org.example/lib@1"}) || r.Summary.Unattributed != 3 || r.Summary.DuplicatePURLCount != 1 {
		t.Fatalf("sample vs raw counts: %+v", r.Summary)
	}
}

func TestBindingTargetIDLimit(t *testing.T) {
	for _, n := range []int{2048, 2049} {
		data := snapshotBytes(t, []dircuemap.ReportBinding{{ReportSHA256: strings.Repeat("a", 64), TargetID: strings.Repeat("x", n)}})
		var raw any
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatal(err)
		}
		_, err := dircuemap.ParseReportBindings(data)
		if (schema.ValidateReportBindings(raw) == nil) != (n == 2048) || (err == nil) != (n == 2048) {
			t.Errorf("unexpected target_id acceptance at %d", n)
		}
	}
}

func TestReconcileWithholdsCredentialLikeNpmSegments(t *testing.T) {
	s := saveFixture(t, map[string]string{"package.json": `{"name":"app","dependencies":{"@ghp_FAKE_ONLY/example":"1.0.0","@org/ghp_FAKE_ONLY":"1.2.3"}}`}, snapshotOptions())
	a := cyclone(`{"name":"example","type":"library","purl":"pkg:npm/%40ghp_FAKE_ONLY/example@1.0.0"}`, "")
	r := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "package.json")}})
	if strings.Contains(string(snapshotBytes(t, r)), "FAKE_ONLY") || r.Summary.Indeterminate != 2 {
		t.Fatal("sensitive scoped package name escaped reconciliation filtering")
	}
	for _, row := range r.Reports[0].Comparisons {
		if row.Reason != "unresolved_declaration_identity" {
			t.Errorf("unexpected reason for withheld identity %s", row.Reason)
		}
	}
}

func TestReconcileMavenArtifactQualifiers(t *testing.T) {
	s := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	for _, tc := range []struct{ query, status string }{
		{"type=jar", "supported_match"},
		{"classifier=sources", "indeterminate"},
		{"type=war", "indeterminate"},
	} {
		a := cyclone(strings.Replace(lib, "@1", "@1?"+tc.query, 1), "")
		r := reconcile(t, s, []dircuemap.ReportAttachment{a}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(s, a, "pom.xml")}})
		if row := r.Reports[0].Comparisons[0]; row.Status != tc.status {
			t.Errorf("unexpected result for %s: %+v", tc.query, row)
		}
	}
}
