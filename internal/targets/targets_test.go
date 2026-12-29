package targets

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/formats"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func candidate(p string, b []byte) *formats.Candidate {
	return &formats.Candidate{Path: p, Size: int64(len(b)), Read: func(_ context.Context, n int64) ([]byte, int64, error) {
		return bytes.Clone(b[:min(n, int64(len(b)))]), int64(len(b)), nil
	}}
}
func TestFortyCandidatesSeparateBudgets(t *testing.T) {
	r := New(Limits{Rows: 40})
	for i := 0; i < 40; i++ {
		if err := r.Observe(context.Background(), *candidate(fmt.Sprintf("lib/%02d.jar", i), []byte("opaque")), "archive"); err != nil {
			t.Fatal(err)
		}
	}
	r.Finish()
	if len(r.Entries) != 40 || r.Coverage.Enumeration != "complete" || r.Coverage.Identity != "complete" {
		t.Fatalf("%+v", r.Coverage)
	}
	uninspected := 0
	for _, e := range r.Entries {
		if e.Inspection.Status == "uninspected" {
			uninspected++
		}
		if e.Identity.SHA256 == "" {
			t.Fatal("unhashed candidate")
		}
	}
	if uninspected != 8 {
		t.Fatalf("uninspected=%d", uninspected)
	}
	if err := Validate(r, nil); err != nil {
		t.Fatal(err)
	}
}
func TestWholeIdentityDistinguishesTail(t *testing.T) {
	a, b := []byte("same-prefix-A"), []byte("same-prefix-B")
	for _, budget := range []int64{4, 100} {
		x, y := New(Limits{HashBytes: budget}), New(Limits{HashBytes: budget})
		x.Observe(context.Background(), *candidate("x.jar", a), "archive")
		y.Observe(context.Background(), *candidate("x.jar", b), "archive")
		if budget == 4 {
			if x.Entries[0].Identity.SHA256 != "" || x.Entries[0].Identity.PrefixSHA256 != y.Entries[0].Identity.PrefixSHA256 {
				t.Fatal("prefix evidence confused")
			}
		} else if x.Entries[0].Identity.SHA256 == y.Entries[0].Identity.SHA256 {
			t.Fatal("tail missed")
		}
	}
}
func TestArchiveMemberAddressAndBudget(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, n := range []string{"lib/child.jar", "../unsafe.jar", "pom.xml"} {
		w, _ := z.Create(n)
		w.Write([]byte("opaque"))
	}
	z.Close()
	r := New(Limits{})
	r.Observe(context.Background(), *candidate("outer.zip", b.Bytes()), "archive")
	r.Finish()
	if len(r.Entries) != 3 {
		t.Fatalf("entries=%+v", r.Entries)
	}
	if r.Entries[0].Identity.Status != "complete" || r.Entries[0].Membership != "partial" {
		t.Fatalf("parent=%+v", r.Entries[0])
	}
	for _, e := range r.Entries[1:] {
		if e.ParentArchive != r.Entries[0].ID || e.Identity.Status != "uninspected" {
			t.Fatal(e)
		}
	}
	if err := Validate(r, nil); err != nil {
		t.Fatal(err)
	}
	r = New(Limits{Rows: 1})
	r.Observe(context.Background(), *candidate("outer.zip", b.Bytes()), "archive")
	r.Finish()
	if r.Coverage.Enumeration != "partial" {
		t.Fatal("row cap claimed absence")
	}
	// An oversized parent row must account for the children already enumerated.
	r = New(Limits{OutputBytes: 4096})
	name := strings.Repeat("dir/", 450) + "outer.zip"
	if err := r.Observe(t.Context(), *candidate(name, b.Bytes()), "archive"); err != nil {
		t.Fatal(err)
	}
	r.Finish()
	if len(r.Entries) != 0 || r.Coverage.Observed != 4 || r.Coverage.Omitted != 4 || r.Omissions["output_limit"] != 3 || r.Omissions["archive_member_invalid"] != 1 {
		t.Fatal(r.Coverage, r.Omissions)
	}
	if err := Validate(r, nil); err != nil {
		t.Fatal(err)
	}
	r.Omissions["output_limit"]--
	if Validate(r, nil) == nil {
		t.Fatal("accepted missing target omission")
	}
	r.Omissions["output_limit"] += 2
	if Validate(r, nil) == nil {
		t.Fatal("accepted inflated target omission")
	}
}
func TestAssociationsPreserveOverlap(t *testing.T) {
	r := New(Limits{})
	r.Observe(context.Background(), *candidate("vendor/x.jar", []byte("jar")), "archive")
	d := &mapdoc.Document{ResolutionUnits: &mapdoc.ResolutionReport{Units: []mapdoc.ResolutionUnit{{ID: "a", Root: ".", Members: []string{"pom.xml"}, Relationships: []mapdoc.ResolutionRelationship{{From: "pom.xml", To: "vendor/x.jar", Kind: "system", Evidence: "pom.xml"}}}, {ID: "b", Root: "vendor"}}}}
	r.Associate(d)
	if len(r.Entries[0].Associations) != 3 {
		t.Fatalf("%+v", r.Entries[0])
	}
	a, _ := json.Marshal(r)
	r.Associate(d)
	b, _ := json.Marshal(r)
	if !bytes.Equal(a, b) {
		t.Fatal("association is not idempotent")
	}
	if err := Validate(r, d); err != nil {
		t.Fatal(err)
	}
}
func TestLimitsAndDeterminism(t *testing.T) {
	if _, err := NormalizeLimits(Limits{Rows: -1}); err == nil {
		t.Fatal("negative rows accepted")
	}
	var previous []byte
	for run := 0; run < 3; run++ {
		r := New(Limits{Rows: 2})
		for _, p := range []string{"a.jar", "b.jar", "c.jar"} {
			r.Observe(context.Background(), *candidate(p, []byte("artifact")), "archive")
		}
		r.Finish()
		if len(r.Entries) != 2 || r.Coverage.Omitted != 1 || r.Coverage.Enumeration != "partial" {
			t.Fatal(r.Coverage)
		}
		b, _ := json.Marshal(r)
		if run > 0 && !bytes.Equal(previous, b) {
			t.Fatal("unstable")
		}
		previous = b
	}
}
func BenchmarkInventoryForty(b *testing.B) {
	data := bytes.Repeat([]byte("artifact"), 1024)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		r := New(Limits{})
		for j := 0; j < 40; j++ {
			r.Observe(context.Background(), *candidate(fmt.Sprintf("%02d.jar", j), data), "archive")
		}
		r.Finish()
	}
}

func TestDeclaredArtifactFactsOutsideUnits(t *testing.T) {
	r := New(Limits{})
	for _, p := range []string{"lib/local.jar", "lib/Hint.dll", "other.build"} {
		kind := Kind(p, false)
		if kind == "" {
			kind = "manifest"
		}
		r.Observe(context.Background(), *candidate(p, []byte("input")), kind)
	}
	node := mapdoc.Node{ID: "component:owner", Kind: mapdoc.NodeComponent, Facts: []mapdoc.Fact{{Kind: "artifact_reference", State: "present", Value: "lib/local.jar", Evidence: []mapdoc.Evidence{{Basis: mapdoc.BasisDeclaredConfig, Path: "pom.xml"}}}, {Kind: "artifact_reference", State: "present", Value: "lib/Hint.dll", Evidence: []mapdoc.Evidence{{Basis: mapdoc.BasisDeclaredConfig, Path: "app.csproj"}}}}}
	d := &mapdoc.Document{Nodes: []mapdoc.Node{node}, ResolutionUnits: &mapdoc.ResolutionReport{Unassigned: []mapdoc.ResolutionUnassigned{{Path: "other.build", Reason: "unmodeled"}}}}
	r.Associate(d)
	for _, e := range r.Entries[:2] {
		if len(e.Associations) != 1 || e.Associations[0].ComponentID != node.ID || e.Associations[0].Relation != "declared_local_reference" {
			t.Fatal(e.Associations)
		}
	}
	if !slices.Contains(r.Entries[2].Roles, "unassigned_manifest") {
		t.Fatal(r.Entries[2])
	}
	if err := Validate(r, d); err != nil {
		t.Fatal(err)
	}
}
func TestUntrustedTargetValidation(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.Create("lib/child.jar")
	w.Write([]byte("child"))
	z.Close()
	r := New(Limits{})
	r.Observe(context.Background(), *candidate("outer.zip", b.Bytes()), "archive")
	r.Finish()
	slices.Reverse(r.Entries)
	if err := Validate(r, nil); err != nil {
		t.Fatalf("ordering affects validation: %v", err)
	}
	r.Entries[0].ParentArchive = "missing"
	if err := Validate(r, nil); err == nil {
		t.Fatal("dangling parent accepted")
	}
	r = New(Limits{})
	r.Observe(context.Background(), *candidate("x.jar", []byte("input")), "archive")
	r.Entries[0].Membership = ""
	if err := Validate(r, nil); err == nil {
		t.Fatal("missing membership accepted")
	}
}
func TestReadFailuresConsumeBudgets(t *testing.T) {
	r := New(Limits{HashBytes: 10, InspectionBytes: 10, InspectionFiles: 1})
	calls := 0
	c := formats.Candidate{Path: "x.jar", Size: 10, Read: func(_ context.Context, n int64) ([]byte, int64, error) { calls++; return nil, 0, fmt.Errorf("failure") }}
	r.Observe(context.Background(), c, "archive")
	c.Path = "y.jar"
	r.Observe(context.Background(), c, "archive")
	if calls != 1 || r.Coverage.HashBytes != 10 || r.Coverage.InspectionBytes != 10 {
		t.Fatal(calls, r.Coverage)
	}
}

func TestAssociationExpansionBoundBeforeRetention(t *testing.T) {
	r := New(Limits{OutputBytes: 8192})
	for i := 0; i < 10; i++ {
		r.Observe(context.Background(), *candidate(fmt.Sprintf("lib/%02d.jar", i), []byte("jar")), "archive")
	}
	d := &mapdoc.Document{ResolutionUnits: &mapdoc.ResolutionReport{}}
	for i := 0; i < 500; i++ {
		d.ResolutionUnits.Units = append(d.ResolutionUnits.Units, mapdoc.ResolutionUnit{ID: fmt.Sprintf("unit:%04d", i), Root: "."})
	}
	r.Associate(d)
	b, _ := json.Marshal(r)
	if len(b) > r.Limits.OutputBytes || r.Omissions["association_limit"] == 0 {
		t.Fatal(len(b), r.Omissions)
	}
	for _, e := range r.Entries {
		if len(e.Associations) > maxAssociations {
			t.Fatal("association cap exceeded")
		}
	}
	if err := Validate(r, d); err != nil {
		t.Fatal(err)
	}
}

func TestMinimumOutputBudgetRetainsEvidence(t *testing.T) {
	r := New(Limits{OutputBytes: 4096})
	for i := 0; i < 20; i++ {
		r.Observe(context.Background(), *candidate(fmt.Sprintf("%02d.jar", i), []byte("opaque")), "archive")
	}
	r.Finish()
	if len(r.Entries) == 0 {
		t.Fatal("minimum output limit retained no rows")
	}
	b, _ := json.Marshal(r)
	if len(b) > 4096 {
		t.Fatal("output overflow", len(b))
	}
	if err := Validate(r, nil); err != nil {
		t.Fatal(err)
	}
}
func TestEmbeddedContainerContextAndTrimmedMembership(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, n := range []string{"Containerfile", "lib/child.jar"} {
		w, _ := z.Create(n)
		w.Write([]byte("payload"))
	}
	z.Close()
	r := New(Limits{})
	r.Observe(context.Background(), *candidate("outer.zip", b.Bytes()), "archive")
	r.Finish()
	if len(r.Entries) != 3 || r.Entries[1].ContextCoverage != "unknown" {
		t.Fatal(r.Entries)
	}
	parentBytes, _ := json.Marshal(r.Entries[0])
	childBytes, _ := json.Marshal(r.Entries[1])
	r.Limits.OutputBytes = outputReserve + len(parentBytes) + len(childBytes) + 3
	r.boundOutput()
	r.Finish()
	if len(r.Entries) != 2 || r.Entries[0].Membership != "partial" {
		t.Fatal(r.Entries)
	}
	if err := Validate(r, nil); err == nil {
		t.Fatal("test lowered output limit below public minimum and validation should reject it")
	}
}

func TestRejectInconsistentExtentAndAccounting(t *testing.T) {
	for _, mutate := range []func(*Report){
		func(r *Report) { r.Coverage.HashBytes-- },
		func(r *Report) {
			e := &r.Entries[0].Inspection
			e.Status, e.Metadata.Status, e.Metadata.WithheldFields = "complete", "complete", 1
		},
		func(r *Report) { r.Coverage.InspectionBytes-- },
		func(r *Report) { r.Entries[0].Inspection.Metadata.SHA256 = digest([]byte("other")) },
		func(r *Report) { r.Entries[0].Inspection.Metadata = nil; r.Entries[0].Inspection.Status = "complete" },
	} {
		r := New(Limits{})
		if err := r.Observe(t.Context(), *candidate("a.jar", []byte("input")), "archive"); err != nil {
			t.Fatal(err)
		}
		r.Finish()
		mutate(r)
		if Validate(r, nil) == nil {
			t.Fatal("accepted inconsistent target evidence")
		}
	}
}
func TestTargetSignatureAndNamedCandidates(t *testing.T) {
	for _, b := range [][]byte{{'P', 'K', 5, 6}, {'7', 'z', 0xbc, 0xaf, 0x27, 0x1c}} {
		if Signature(b) != "archive" {
			t.Fatalf("missing archive signature: %x", b)
		}
	}
	for _, b := range [][]byte{{0xbe, 0xba, 0xfe, 0xca}, {0xca, 0xfe, 0xba, 0xbf}, {0xbf, 0xba, 0xfe, 0xca}} {
		if Signature(b) != "compiled_artifact" {
			t.Fatalf("missing fat Mach-O signature: %x", b)
		}
	}
	for _, p := range []string{"Makefile", "Pipfile", "pubspec.yaml", "node_modules/a/package.json", "vendor/package.json"} {
		if Kind(p, false) != "manifest" {
			t.Fatalf("manifest disappeared: %s", p)
		}
	}
	for _, p := range []string{".Dockerfile", "app.Dockerfile", "app.Containerfile", "docker/Dockerfile.debug"} {
		if Kind(p, false) != "container_definition" {
			t.Fatalf("container definition disappeared: %s", p)
		}
	}
}
func TestAssociationAdmissionIndependentOfEvidenceOrder(t *testing.T) {
	d := &mapdoc.Document{ResolutionUnits: &mapdoc.ResolutionReport{Units: []mapdoc.ResolutionUnit{{ID: "unit", Root: "unrelated"}}}}
	for i := 0; i < 400; i++ {
		d.ResolutionUnits.Units[0].Inputs = append(d.ResolutionUnits.Units[0].Inputs, mapdoc.ResolutionInput{Path: fmt.Sprintf("lib/%03d.jar", i)})
	}
	build := func() []byte {
		r := New(Limits{OutputBytes: 4096})
		r.Observe(t.Context(), *candidate("lib/000.jar", []byte("jar")), "archive")
		r.Associate(d)
		b, _ := json.Marshal(r)
		return b
	}
	a := build()
	slices.Reverse(d.ResolutionUnits.Units[0].Inputs)
	b := build()
	if !bytes.Equal(a, b) {
		t.Fatalf("input attachment order changed bounded associations:\n%s\n%s", a, b)
	}
}
func TestRejectDriveArchivePathsAndContradictoryReadScopes(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.Create("C:/private/child.jar")
	w.Write([]byte("child"))
	z.Close()
	r := New(Limits{})
	r.Observe(t.Context(), *candidate("outer.zip", b.Bytes()), "archive")
	r.Finish()
	if len(r.Entries) != 1 || r.Entries[0].Membership != "partial" || r.Omissions["archive_member_invalid"] != 1 {
		t.Fatalf("drive-prefixed member admitted: %+v", r)
	}
	if err := Validate(r, nil); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Report){func(r *Report) { r.Entries[0].Inspection.Metadata.ReadScope = "prefix" }, func(r *Report) {
		r.Entries[0].Identity = Identity{Status: "uninspected", Bytes: 1}
		r.Coverage.Identity = "partial"
		r.Status = "partial"
	}} {
		r = New(Limits{})
		r.Observe(t.Context(), *candidate("x.jar", []byte("input")), "archive")
		r.Finish()
		mutate(r)
		if Validate(r, nil) == nil {
			t.Fatal("contradictory extent admitted")
		}
	}
}

func TestAssociationOmissionForOversizedReference(t *testing.T) {
	r := New(Limits{})
	if err := r.Observe(t.Context(), *candidate("a.jar", []byte("input")), "archive"); err != nil {
		t.Fatal(err)
	}
	d := &mapdoc.Document{ResolutionUnits: &mapdoc.ResolutionReport{Units: []mapdoc.ResolutionUnit{{ID: strings.Repeat("u", 2049), Root: "."}}}}
	r.Associate(d)
	if len(r.Entries[0].Associations) != 0 || r.Omissions["association_limit"] != 1 || r.Status != "partial" {
		t.Fatal(r)
	}
	if err := Validate(r, d); err != nil {
		t.Fatal(err)
	}
}
