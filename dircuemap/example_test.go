package dircuemap_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func ExampleBuild() {
	dir, err := os.MkdirTemp("", "dircue-example-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	options := dircuemap.DefaultOptions()
	options.Source = "directory"
	doc, err := dircuemap.Build(context.Background(), dir, options)
	if err != nil {
		panic(err)
	}
	fmt.Println(doc.Source.Mode)
	// Output: directory
}

func TestBuildCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := dircuemap.Build(ctx, t.TempDir(), dircuemap.Options{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

func ExampleSnapshot() {
	root, err := os.MkdirTemp("", "dircue-snapshot-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(root)
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"app"}`), 0600); err != nil {
		panic(err)
	}
	report, err := dircuemap.Snapshot(context.Background(), root, dircuemap.SnapshotOptions{
		Map:     dircuemap.Options{Source: "directory"},
		Targets: &dircuemap.TargetLimits{},
		Content: true,
	})
	if err != nil {
		panic(err)
	}
	fmt.Println(report.Kind, report.Content.Total.Files, report.Targets.Entries[0].Path)
	// Output: snapshot 1 package.json
}

func ExampleCompareSnapshots() {
	root, err := os.MkdirTemp("", "dircue-compare-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(root)
	capture := func(manifest string) []byte {
		if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(manifest), 0600); err != nil {
			panic(err)
		}
		snapshot, err := dircuemap.Snapshot(context.Background(), root, dircuemap.SnapshotOptions{
			Map: dircuemap.Options{Source: "directory", ResolutionUnits: true},
		})
		if err != nil {
			panic(err)
		}
		data, err := json.Marshal(snapshot)
		if err != nil {
			panic(err)
		}
		return data
	}
	base := capture(`{"name":"app","dependencies":{"lib":"1.0.0"}}`)
	head := capture(`{"name":"app","dependencies":{"lib":"2.0.0"}}`)

	diff, err := dircuemap.CompareSnapshots(base, head)
	if err != nil {
		panic(err)
	}
	for _, unit := range diff.ResolutionUnits.Units {
		for _, change := range unit.DependencyDelta.Changed {
			fmt.Println(change.HeadValue.Coordinate, change.BaseValue.Version, "->", change.HeadValue.Version)
		}
	}
	// Output: lib 1.0.0 -> 2.0.0
}

func ExampleReconcile() {
	root, err := os.MkdirTemp("", "dircue-reconcile-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(root)
	manifest := []byte(`{"name":"app","dependencies":{"lib":"1.0.0"}}`)
	if err := os.WriteFile(filepath.Join(root, "package.json"), manifest, 0600); err != nil {
		panic(err)
	}
	snapshot, err := dircuemap.Snapshot(context.Background(), root, dircuemap.SnapshotOptions{
		Map: dircuemap.Options{Source: "directory", ResolutionUnits: true},
	})
	if err != nil {
		panic(err)
	}
	saved, err := json.Marshal(snapshot)
	if err != nil {
		panic(err)
	}

	// The caller asserts which source and member these exact report bytes describe.
	bom := []byte(`{"bomFormat":"CycloneDX","specVersion":"1.6","version":1,"components":[{"type":"library","name":"lib","purl":"pkg:npm/lib@1.0.0"}]}`)
	attachments := []dircuemap.ReportAttachment{{Kind: "cyclonedx-json", Data: bom}}
	binding := dircuemap.ReportBinding{
		ReportSHA256:   fmt.Sprintf("%x", sha256.Sum256(bom)),
		SnapshotSHA256: fmt.Sprintf("%x", sha256.Sum256(saved)),
		MemberID:       "package.json", Scope: "all",
	}
	result, err := dircuemap.Reconcile(saved, attachments, dircuemap.ReconcileOptions{
		Bindings: []dircuemap.ReportBinding{binding},
	})
	if err != nil {
		panic(err)
	}
	for _, comparison := range result.Reports[0].Comparisons {
		fmt.Println(comparison.Coordinate, comparison.Status, comparison.DirectEdge)
	}
	// Output: lib supported_match unknown
}
