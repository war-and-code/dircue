package scanner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/declarations"
)

func TestResolutionReusesProjectRead(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte("<project/>"), 0600); err != nil {
		t.Fatal(err)
	}
	opts := Options{Source: "directory", ResolutionUnits: true}
	first, err := Scan(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	opts.Projects = true
	combined, err := Scan(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	r := first.ResolutionUnits
	if len(r.Units) != 1 || r.Units[0].Fingerprint.Digest == "" || !reflect.DeepEqual(r, combined.ResolutionUnits) {
		t.Fatalf("ordinary=%+v combined=%+v", r, combined.ResolutionUnits)
	}
	opts.Projects = false
	opts.MaxFileBytes = 4
	limited, err := Scan(t.Context(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	if u := limited.ResolutionUnits.Unassigned; len(u) != 1 || u[0].Reason != "manifest_oversize" {
		t.Fatalf("expected oversize manifest, got %+v", u)
	}
}

func BenchmarkResolutionInventory(b *testing.B) {
	data := []byte("<project><artifactId>app</artifactId></project>")
	size := int64(len(data))
	for _, enabled := range []bool{false, true} {
		name := "declarations"
		if enabled {
			name = "resolution"
		}
		b.Run(name, func(b *testing.B) {
			reads := 0
			read := func(context.Context, int64) ([]byte, int64, error) { reads++; return data, size, nil }
			b.ReportAllocs()
			for b.Loop() {
				var inventory resolutionInventory
				file := &declarations.Candidate{Path: "pom.xml", Size: size, Read: read}
				if enabled {
					inventory.observe(result{path: file.Path, declarationFile: file}, 0)
				}
				collector := declarations.New("directory", "", 0)
				collector.Add(file.Path, file)
				report, err := collector.Finish(b.Context())
				if err != nil {
					b.Fatal(err)
				}
				if enabled && len(inventory.finish(report).Units) != 1 {
					b.Fatal("expected one unit")
				}
			}
			if reads != b.N {
				b.Fatalf("expected one read per manifest, got %d for %d", reads, b.N)
			}
			b.ReportMetric(float64(reads)/float64(b.N), "reads/op")
		})
	}
}

func TestResolutionCandidateLimitKeepsStablePrefix(t *testing.T) {
	var forward, reverse resolutionInventory
	const count = declarations.MaxDocuments + 2
	for i := range count {
		forward.observe(result{path: fmt.Sprintf("%05d/pom.xml", i)}, 0)
		reverse.observe(result{path: fmt.Sprintf("%05d/pom.xml", count-1-i)}, 0)
	}
	r := &declarations.Report{Status: "complete"}
	got := forward.finish(r)
	if got.InventoryComplete || got.OmittedManifests != 2 || len(got.Unassigned) != declarations.MaxDocuments || !reflect.DeepEqual(got, reverse.finish(r)) {
		t.Fatalf("unstable or incomplete accounting, retained %d, omitted %d", len(got.Unassigned), got.OmittedManifests)
	}
	for i, u := range got.Unassigned {
		if u.Path != fmt.Sprintf("%05d/pom.xml", i) || u.Reason != "manifest_nonregular" {
			t.Fatal(u)
		}
	}
}

func TestResolutionMissingGitObject(t *testing.T) {
	var a resolutionInventory
	a.observe(result{path: "pom.xml", omission: "missing_git_object"}, 0)
	got := a.finish(&declarations.Report{Status: "complete"})
	if got.InventoryComplete || len(got.Unassigned) != 1 || got.Unassigned[0].Reason != "manifest_unreadable" {
		t.Fatal(got)
	}
}

func TestResolutionMixedManifestEviction(t *testing.T) {
	var inventory resolutionInventory
	collector := declarations.New("directory", "", 0)
	pom := &declarations.Candidate{Path: "z/pom.xml", Size: 10, Read: func(context.Context, int64) ([]byte, int64, error) {
		t.Fatal("evicted POM was read")
		return nil, 0, nil
	}}
	inventory.observe(result{path: pom.Path, declarationFile: pom}, 0)
	collector.Add(pom.Path, pom)
	for i := range declarations.MaxDocuments {
		file := &declarations.Candidate{Path: fmt.Sprintf("a%04d/package.json", i), Size: 2, Read: func(context.Context, int64) ([]byte, int64, error) { return []byte("{}"), 2, nil }}
		collector.Add(file.Path, file)
	}
	r, err := collector.Finish(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := inventory.finish(r)
	if got.InventoryComplete || got.OmittedManifests != 0 || len(got.Units) != 0 || len(got.Unassigned) != 1 || got.Unassigned[0].Path != pom.Path || got.Unassigned[0].Reason != "manifest_uninspected" {
		t.Fatalf("mixed manifest limit: %+v", got)
	}
}

func TestResolutionTreeLimit(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"pom.xml": "<project/>", "x/pom.xml": "<project/>", "z.txt": "z"})
	for _, source := range []string{"directory", "git"} {
		report, err := Scan(t.Context(), root, Options{Source: source, MaxTreeSize: 2, ResolutionUnits: true})
		if err != nil {
			t.Fatal(err)
		}
		if r := report.ResolutionUnits; r == nil || r.InventoryComplete || len(r.Units) != 0 {
			t.Fatalf("%s cap: %+v", source, r)
		}
	}
}
