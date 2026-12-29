package dircuemap_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

// BenchmarkScope compares the scoped inventory to the full map that formerly
// backed it. Both skip the whole-directory digest and return the same one unit.
func BenchmarkScope(b *testing.B) {
	root := b.TempDir()
	for i := range 2048 {
		name := filepath.Join(root, fmt.Sprintf("Class%d.java", i))
		body := fmt.Sprintf("class Class%d { public static void main(String[] args) { } }", i)
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			b.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "pom.xml"), []byte("<project><artifactId>app</artifactId></project>"), 0600); err != nil {
		b.Fatal(err)
	}
	opts := dircuemap.Options{Source: "directory", Workers: 4, ResolutionUnits: true, DigestScope: "off"}
	b.Run("map-no-digest", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			d, err := dircuemap.Build(b.Context(), root, opts)
			if err != nil {
				b.Fatal(err)
			}
			if d.ResolutionUnits == nil || len(d.ResolutionUnits.Units) != 1 {
				b.Fatal("expected one Maven unit in map")
			}
		}
	})
	b.Run("scope", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			r, err := dircuemap.Scope(b.Context(), root, opts, dircuemap.ScopeRequest{Subtree: "."})
			if err != nil {
				b.Fatal(err)
			}
			if len(r.After.Units) != 1 {
				b.Fatal("expected one Maven unit in scope")
			}
		}
	})
}
