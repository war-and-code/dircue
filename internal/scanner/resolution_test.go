package scanner

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/war-and-code/dircue/internal/declarations"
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
