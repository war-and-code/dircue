package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Set DIRCUE_BENCH_CORPUS to the golden corpus to measure deployment-relevant
// overhead. The fallback is synthetic and must not be presented as that gate.
func BenchmarkMapStatsOverhead(b *testing.B) {
	root := os.Getenv("DIRCUE_BENCH_CORPUS")
	if root == "" {
		root = b.TempDir()
		for i := 0; i < 100; i++ {
			name := filepath.Join(root, fmt.Sprintf("file%03d.go", i))
			if err := os.WriteFile(name, []byte("package sample\nfunc F() {}\n"), 0600); err != nil {
				b.Fatal(err)
			}
		}
	}
	for _, enabled := range []bool{false, true} {
		name := "disabled"
		if enabled {
			name = "enabled"
		}
		b.Run(name, func(b *testing.B) {
			stats := filepath.Join(b.TempDir(), "stats.json")
			args := []string{"map", "--source", "directory", "--json", "--set", "source.digest=off"}
			if enabled {
				args = append(args, "--stats-json", stats)
			}
			args = append(args, root)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := Execute(context.Background(), args, io.Discard, io.Discard); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
