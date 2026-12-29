package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProgressProfilesAndStats(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0600)
	outDir := t.TempDir()
	stats := filepath.Join(outDir, "stats.json")
	trace := filepath.Join(outDir, "trace.out")
	block := filepath.Join(outDir, "block.out")
	mutex := filepath.Join(outDir, "mutex.out")
	out, errout, err := invoke("map", "--source", "directory", "--json", "--stats-json", stats, "--trace", trace, "--blockprofile", block, "--mutexprofile", mutex, "--progress=json", root)
	if err != nil {
		t.Fatalf("%v %s", err, errout)
	}
	if !json.Valid([]byte(out)) {
		t.Fatal("stdout is not map JSON")
	}
	lines := strings.Split(strings.TrimSpace(errout), "\n")
	if len(lines) < 2 {
		t.Fatal(errout)
	}
	for _, line := range lines {
		if !json.Valid([]byte(line)) {
			t.Fatalf("non-JSON progress: %q", line)
		}
	}
	for _, p := range []string{stats, trace, block, mutex} {
		i, e := os.Stat(p)
		if e != nil || i.Size() == 0 {
			t.Fatalf("%s: %v", p, e)
		}
	}
	raw, _ := os.ReadFile(stats)
	if !strings.Contains(string(raw), "\"workers\"") || !strings.Contains(string(raw), "\"git\"") {
		t.Fatal(string(raw))
	}
}
func TestEnforcementFallbackAndStrict(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0600)
	out, stderr, err := invoke("map", "--source", "directory", "--json", "--enforce-limits", "--memory-limit", "64MiB", "--cpu-limit", "0.5", root)
	if err != nil || !strings.Contains(stderr, "enforcement unavailable") || !strings.Contains(out, "\"enforcement_backend\": \"gomemlimit\"") {
		t.Fatalf("%s %s %v", out, stderr, err)
	}
	_, _, err = invoke("map", "--source", "directory", "--strict-limits", "--memory-limit", "64MiB", root)
	if err == nil {
		t.Fatal("strict unexpectedly succeeded")
	}
}
