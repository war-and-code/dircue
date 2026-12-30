// This fixture is compiled and run from a separate module by TestExternalConsumer.
package consumer_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
	"github.com/war-and-code/dircue/v2/schema"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func validatedJSON(t *testing.T, report any, validate func(any) error) []byte {
	t.Helper()
	data, err := json.Marshal(report)
	check(t, err)
	var decoded any
	check(t, json.Unmarshal(data, &decoded))
	check(t, validate(decoded))
	return data
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func TestPublicAPI(t *testing.T) {
	names := schema.Names()
	for _, name := range []string{"map", "map-scope", "profile", "snapshot", "snapshot-compare", "report-bindings", "reconciliation"} {
		data, err := schema.Export(name)
		check(t, err)
		if !slices.Contains(names, name) || !json.Valid(data) {
			t.Fatalf("missing or invalid schema %s", name)
		}
	}

	root := t.TempDir()
	const member = "package.json"
	write := func(version string) {
		check(t, os.WriteFile(filepath.Join(root, member), []byte(fmt.Sprintf(`{"name":"app","dependencies":{"lib":"%s"}}`, version)), 0600))
	}
	write("1.0.0")
	opts := dircuemap.DefaultOptions()
	opts.Source, opts.ResolutionUnits = "directory", true
	doc, err := dircuemap.Build(t.Context(), root, opts)
	check(t, err)
	check(t, mapdoc.Validate(doc))
	data, err := mapdoc.Marshal(doc)
	check(t, err)
	loaded, err := mapdoc.UnmarshalStrict(data)
	check(t, err)
	if loaded.SchemaVersion != mapdoc.SchemaVersion || loaded.Source.Mode != "directory" || loaded.ResolutionUnits == nil || len(loaded.ResolutionUnits.Units) != 1 {
		t.Fatal("unexpected map")
	}
	unit := loaded.ResolutionUnits.Units[0]
	scope, err := dircuemap.Scope(t.Context(), root, opts, dircuemap.ScopeRequest{Subtree: "."})
	check(t, err)
	if len(scope.After.Units) != 1 || scope.After.Units[0].ID != unit.ID || scope.Before != nil {
		t.Fatal("unexpected scope")
	}

	contextID := digest([]byte("configuration"))
	contexts, err := dircuemap.ParseGenerationContexts([]byte(fmt.Sprintf(`[{"kind":"member","id":"%s","scope":"all","sha256":"%s"}]`, member, contextID)))
	check(t, err)
	capture := func() []byte {
		s, err := dircuemap.Snapshot(t.Context(), root, dircuemap.SnapshotOptions{
			Map: opts, Contexts: contexts, Targets: &dircuemap.TargetLimits{Rows: 8}, Content: true,
		})
		check(t, err)
		validatedJSON(t, s.Profile, schema.ValidateProfile)
		return validatedJSON(t, s, schema.ValidateSnapshot)
	}
	base := capture()
	write("2.0.0")
	head := capture()
	check(t, os.RemoveAll(root))

	saved, err := dircuemap.ReadSnapshot(head)
	check(t, err)
	var profile *dircuemap.Profile = saved.Profile
	var content *dircuemap.ContentReport = saved.Content
	var inventory *dircuemap.TargetInventory = saved.Targets
	if saved.SchemaVersion != dircuemap.SnapshotSchemaVersion || profile == nil || content == nil || inventory == nil {
		t.Fatal("missing snapshot sections")
	}
	if profile.Discovery.Source.Mode != "directory" || content.Total.Files != 1 || len(inventory.Entries) != 1 {
		t.Fatal("unexpected snapshot inventory")
	}
	if len(saved.Contexts) != 1 || saved.Contexts[0].SHA256 != contextID {
		t.Fatal("generation context lost")
	}
	var target dircuemap.Target = inventory.Entries[0]
	if target.Path != member || target.Identity.SHA256 == "" || len(target.Associations) == 0 {
		t.Fatal("missing manifest identity or ownership")
	}

	diff, err := dircuemap.CompareSnapshots(base, head)
	check(t, err)
	validatedJSON(t, diff, schema.ValidateSnapshotComparison)
	if diff.Base.SHA256 != digest(base) || diff.Head.SHA256 != digest(head) || len(diff.ResolutionUnits.Units) != 1 {
		t.Fatal("unexpected comparison")
	}
	var delta dircuemap.DependencyDelta = diff.ResolutionUnits.Units[0].DependencyDelta
	if len(delta.Changed) != 1 || delta.Changed[0].BaseValue.Version != "1.0.0" || delta.Changed[0].HeadValue.Version != "2.0.0" {
		t.Fatalf("unexpected delta: %+v", delta)
	}

	bom := []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","version":1,"components":[{"type":"library","name":"lib","purl":"pkg:npm/lib@2.0.0"}]}`)
	bindingsJSON := validatedJSON(t, []dircuemap.ReportBinding{{
		ReportSHA256: digest(bom), SnapshotSHA256: digest(head), ContextSHA256: contextID,
		UnitID: unit.ID, MemberID: member, TargetID: target.ID, Scope: "all", Coverage: "complete",
	}}, schema.ValidateReportBindings)
	bindings, err := dircuemap.ParseReportBindings(bindingsJSON)
	check(t, err)
	limits := dircuemap.ReconcileLimits{Rows: 64}
	check(t, limits.Validate())
	if err := (dircuemap.ReconcileLimits{Visits: -1}).Validate(); err == nil {
		t.Fatal("accepted invalid limits")
	}
	result, err := dircuemap.Reconcile(head, []dircuemap.ReportAttachment{{Kind: "cyclonedx-json", Data: bom}}, dircuemap.ReconcileOptions{Bindings: bindings, Limits: limits})
	check(t, err)
	validatedJSON(t, result, schema.ValidateReconciliation)
	if result.Summary.UniqueMatches != 1 || len(result.Reports) != 1 || len(result.Reports[0].Comparisons) != 1 {
		t.Fatalf("unexpected reconciliation: %+v", result.Summary)
	}
	row := result.Reports[0].Comparisons[0]
	if row.MemberID != member || row.TargetID != target.ID || row.Status != "supported_match" || row.ObservedVersion != "2.0.0" {
		t.Fatalf("unexpected comparison: %+v", row)
	}
}
