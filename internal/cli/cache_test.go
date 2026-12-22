package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCacheMapColdWarmNoCacheParity(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc main() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	plain, stderr, err := invoke("map", "--source", "directory", "--json", root)
	if err != nil {
		t.Fatalf("%v %s", err, stderr)
	}
	cold, stderr, err := invoke("map", "--source", "directory", "--json", "--cache", cache, root)
	if err != nil {
		t.Fatalf("%v %s", err, stderr)
	}
	warm, stderr, err := invoke("map", "--source", "directory", "--json", "--cache", cache, root)
	if err != nil {
		t.Fatalf("%v %s", err, stderr)
	}
	if string(mapFacts(t, plain)) != string(mapFacts(t, cold)) || string(mapFacts(t, cold)) != string(mapFacts(t, warm)) {
		t.Fatal("cache changed map facts")
	}
	if _, _, err := invoke("map", "--source", "directory", "--cache", filepath.Join(root, "cache"), root); err == nil {
		t.Fatal("cache inside source accepted")
	}
	stats, stderr, err := invoke("cache", "stats", "--cache", cache)
	if err != nil {
		t.Fatalf("%v %s", err, stderr)
	}
	if stats == "" {
		t.Fatal("missing stats")
	}
}

func TestHistoryAndCacheRejectInheritedAnalysisFlags(t *testing.T) {
	for _, args := range [][]string{{"history", "--first-parent", "--source", "directory"}, {"cache", "stats", "--cache", t.TempDir(), "--source", "git"}, {"cache", "prune", "--cache", t.TempDir(), "--max-bytes", "0", "--workers", "1"}} {
		if out, _, err := invoke(args...); err == nil || out != "" {
			t.Fatalf("accepted %v", args)
		}
	}
}
