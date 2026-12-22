package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHistoryTagsColdWarmAndDirectMaps(t *testing.T) {
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = root
		if b, e := c.CombinedOutput(); e != nil {
			t.Fatalf("git %v: %v %s", args, e, b)
		}
	}
	run("init", "-q")
	for _, x := range []struct{ body, tag string }{{"package main\n", "v1"}, {"package main\nfunc main(){}\n", "v2"}} {
		if e := os.WriteFile(filepath.Join(root, "main.go"), []byte(x.body), 0600); e != nil {
			t.Fatal(e)
		}
		run("add", "main.go")
		run("-c", "user.name=Test", "-c", "user.email=t@example.org", "commit", "-qm", x.tag)
		run("tag", x.tag)
	}
	cache := t.TempDir()
	args := []string{"history", "--tags", "v*", "--cache", cache, root}
	cold, stderr, err := invoke(args...)
	if err != nil {
		t.Fatalf("%v %s", err, stderr)
	}
	warm, stderr, err := invoke(args...)
	if err != nil || cold != warm {
		t.Fatalf("history differs: %v %s", err, stderr)
	}
	plain, stderr, err := invoke("history", "--tags", "v*", root)
	if err != nil || plain != warm {
		t.Fatalf("plain differs: %v %s", err, stderr)
	}
	lines := strings.Split(strings.TrimSpace(warm), "\n")
	if len(lines) != 3 {
		t.Fatalf("%s", warm)
	}
	for _, line := range lines[:2] {
		var rec struct {
			Revision string `json:"revision"`
			Map      struct {
				Source struct {
					Commit string `json:"commit"`
				} `json:"source"`
			} `json:"map"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		direct, stderr, err := invoke("map", "--json", "--source", "git", "--rev", rec.Map.Source.Commit, root)
		if err != nil {
			t.Fatalf("%v %s", err, stderr)
		}
		var h map[string]json.RawMessage
		json.Unmarshal([]byte(line), &h)
		var actual, want any
		json.Unmarshal(h["map"], &actual)
		json.Unmarshal(mapFacts(t, direct), &want)
		a, _ := json.Marshal(actual)
		b, _ := json.Marshal(want)
		if string(a) != string(b) {
			t.Fatalf("revision %s differs", rec.Revision)
		}
	}
	series, _, err := invoke("history", "--composition", "--first-parent", "--revs", "v1..v2", root)
	if err != nil || strings.Count(series, "history_composition") != 1 || !strings.Contains(series, `"language":"Go"`) || !strings.Contains(series, `"revisions":1`) {
		t.Fatalf("series %v %s", err, series)
	}
	limited, _, err := invoke("history", "--tags", "v*", "--max-revisions", "1", root)
	if err != nil || !strings.Contains(limited, `"reason":"revision_limit"`) {
		t.Fatalf("limit: %v %s", err, limited)
	}
}

func TestHistoryRejectsUnsafeGitMetadata(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := invoke("history", "--tags", "*", root); err == nil {
		t.Fatal("symlinked git metadata accepted")
	}
	root = t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git", "objects", "info"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "objects", "info", "alternates"), []byte(outside), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := invoke("history", "--first-parent", root); err == nil {
		t.Fatal("alternates accepted")
	}
}
