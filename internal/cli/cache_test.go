package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCacheMapColdWarmNoCacheParity(t *testing.T) {
	t.Setenv("DIRCUE_CACHE_DIR", "")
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
	if plain != cold || cold != warm {
		t.Fatal("cache changed map facts")
	}
	if _, _, err := invoke("map", "--source", "directory", "--cache", filepath.Join(root, "cache"), root); err == nil {
		t.Fatal("cache inside source accepted")
	}
	stats, stderr, err := invoke("cache", "stats", "--cache", cache)
	if err != nil {
		t.Fatalf("%v %s", err, stderr)
	}
	var report struct {
		Entries, Bytes int
		Complete       bool
	}
	if err := json.Unmarshal([]byte(stats), &report); err != nil || report.Entries != 1 || report.Bytes == 0 || !report.Complete {
		t.Fatalf("unexpected stats %s: %v", stats, err)
	}
	t.Setenv("DIRCUE_CACHE_DIR", cache)
	if env, _, err := invoke("cache", "stats"); err != nil || stats != env {
		t.Fatalf("env stats %s %v", env, err)
	}
	if out, _, err := invoke("cache", "prune", "--max-bytes", "0"); err != nil || out != "{\"entries\":0,\"bytes\":0,\"complete\":true}\n" {
		t.Fatalf("prune %s %v", out, err)
	}
	t.Setenv("DIRCUE_CACHE_DIR", root)
	if out, _, err := invoke("map", "--source", "directory", "--cache=", "--json", root); err != nil || out != plain {
		t.Fatalf("cache opt out: %v", err)
	}
}

func TestHistoryAndCacheRejectInheritedAnalysisFlags(t *testing.T) {
	for _, args := range [][]string{{"history", "--first-parent", "--source", "directory"}, {"cache", "stats", "--cache", t.TempDir(), "--source", "git"}, {"cache", "prune", "--cache", t.TempDir(), "--max-bytes", "0", "--workers", "1"}} {
		if out, _, err := invoke(args...); err == nil || out != "" {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestCacheExcludesGitMetadataAndParentRepository(t *testing.T) {
	root := t.TempDir()
	git := historyGit(t, root)
	subdir := filepath.Join(root, "module")
	if err := os.Mkdir(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subdir, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "module/main.go")
	git("commit", "-qm", "initial")
	linked := filepath.Join(t.TempDir(), "linked")
	git("worktree", "add", "-q", "--detach", linked, "HEAD")
	for _, tc := range []struct{ path, dir string }{
		{subdir, filepath.Join(root, "cache")},
		{subdir, filepath.Join(root, ".git", "objects", "cache")},
		{linked, filepath.Join(root, ".git", "cache")},
	} {
		out, stderr, err := invoke("map", "--json", "--source", "git", "--cache", tc.dir, tc.path)
		if err == nil || out != "" || !strings.Contains(err.Error(), "cache directory") {
			t.Errorf("cache under Git metadata: %v %s", err, stderr)
		}
		if _, err := os.Lstat(tc.dir); !os.IsNotExist(err) {
			t.Errorf("cache created at %s", tc.dir)
		}
	}
	if _, stderr, err := invoke("map", "--json", "--source", "git", "--cache", t.TempDir(), linked); err != nil {
		t.Fatalf("outside cache: %v %s", err, stderr)
	}
}

func TestCachePruneRequiresBothDirectoryAndTarget(t *testing.T) {
	t.Setenv("DIRCUE_CACHE_DIR", "")
	cache := t.TempDir()
	for _, args := range [][]string{
		{"cache", "unknown"}, {"cache", "stats"}, {"cache", "prune", "--max-bytes", "1"}, {"cache", "prune", "--cache", cache}, {"cache", "prune", "--cache", cache, "--max-bytes", "-1"},
	} {
		if out, _, err := invoke(args...); err == nil || out != "" {
			t.Fatalf("accepted %v", args)
		}
	}
}
