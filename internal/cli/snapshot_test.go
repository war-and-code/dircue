package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
)

func TestSnapshotRuntimeAndCache(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cpu, memory := runtime.GOMAXPROCS(0), debug.SetMemoryLimit(-1)
	for _, args := range [][]string{{"--cache", cache}, {"--cache", root}, {"--cache="}, {"--memory-limit=1"}, {"--cpu-limit=NaN"}, {"--cpu-limit=1025"}} {
		cmd := append([]string{"snapshot", "--source=directory", "--cpu-limit=0.5", "--memory-limit=64MiB"}, args...)
		got, _, err := invoke(append(cmd, root)...)
		if args[len(args)-1] == cache {
			if err != nil || !json.Valid([]byte(got)) {
				t.Fatalf("cache: %v", err)
			}
			if files, err := os.ReadDir(cache); err != nil || len(files) == 0 {
				t.Fatalf("empty cache: %v", err)
			}
		} else if err == nil || got != "" {
			t.Fatalf("accepted %v", args)
		}
		if runtime.GOMAXPROCS(0) != cpu || debug.SetMemoryLimit(-1) != memory {
			t.Fatalf("runtime settings leaked after %v", args)
		}
	}
}

func TestSnapshotControls(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	b, _, err := invoke("snapshot", "--metrics", "--metrics-scope", "text", "--files", "--metrics-max-file-bytes", "1024", "--lockfiles", "--lockfiles-per-ecosystem", "1", "--registry-configurations-per-ecosystem", "2", root)
	if err != nil {
		t.Fatal(err)
	}
	var r dircuemap.SnapshotReport
	if err = json.Unmarshal([]byte(b), &r); err != nil {
		t.Fatal(err)
	}
	m := r.Profile.Metrics
	if m == nil || m.Scope != "text" || m.Files == nil || m.MaxFileBytes != 1024 || r.Profile.Lockfiles == nil {
		t.Fatalf("ignored snapshot controls: %+v", m)
	}
	for _, args := range [][]string{{"--metrics-max-file-bytes=0"}, {"--source="}, {"--on-error="}, {"--metrics-scope="}, {"--breakdown"}, {"--strategies"}, {"--metrics-scope", "text"}, {"--files"}, {"--functions"}, {"--lockfile-bytes", "512"}, {"--suppress-names"}, {"--tree-size", "0"}, {"--assessment", "--lockfiles-per-ecosystem", "-1"}} {
		if got, _, err := invoke(append(append([]string{"snapshot"}, args...), root)...); err == nil || got != "" {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestSnapshotTreeSummaryAndReadBudget(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "node_modules"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "node_modules", "foo.js"), []byte("let n = 0;"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, summarize := range []bool{true, false} {
		args := []string{"snapshot", "--source", "directory", "--content", "--git-shared-read-bytes=0", root}
		if !summarize {
			args = append(args, "--summarize-trees=false")
		}
		out, _, err := invoke(args...)
		if err != nil {
			t.Fatal(err)
		}
		var r dircuemap.SnapshotReport
		if err = json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatal(err)
		}
		if summarize {
			if len(r.Profile.SummarizedTrees) != 1 || r.Content.Omissions["summarized_tree"] != 1 || r.Content.Status != "partial" {
				t.Fatal("summary lost omission evidence")
			}
		} else if len(r.Profile.SummarizedTrees) != 0 || r.Content.Total.Files != 1 || r.Content.Status != "complete" {
			t.Fatal("explicit expansion lost directory entries")
		}
	}
	for _, arg := range []string{"--git-shared-read-bytes=-1", "--git-shared-read-bytes=67108865"} {
		if out, _, err := invoke("snapshot", arg, root); err == nil || out != "" {
			t.Fatalf("accepted %s", arg)
		}
	}
}
