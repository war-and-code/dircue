package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func historyFixtureBoundary(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	run := historyGit(t, root)
	for i, body := range []string{"package a\n", "package a\nvar A=1\n", "package a\nvar A=2\n"} {
		if err := os.WriteFile(filepath.Join(root, "x.go"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		run("add", "x.go")
		run("-c", "commit.gpgsign=false", "commit", "-qm", body)
		run("tag", []string{"v1", "v2", "v3"}[i])
	}
	return root
}

func TestHistorySelectionAndFirstParentBoundaries(t *testing.T) {
	root := historyFixtureBoundary(t)
	out, stderr, err := invoke("history", "--first-parent", "--revs", "v1..v3", "--every", "2", root)
	if err != nil {
		t.Fatalf("%v %s", err, stderr)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], `"status":"complete"`) || !strings.Contains(lines[1], `"revisions":1`) {
		t.Fatalf("%s", out)
	}
	out, stderr, err = invoke("history", "--tags", "v*", "--max-revisions", "2", root)
	if err != nil {
		t.Fatal(err, stderr)
	}
	lines = strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"revision":"v1"`) || !strings.Contains(lines[1], `"revision":"v2"`) || !strings.Contains(lines[2], `"reason":"revision_limit"`) {
		t.Fatal(out)
	}
}

func TestHistoryAndCacheRejectInvalidControls(t *testing.T) {
	root := historyFixtureBoundary(t)
	cases := [][]string{
		{"history", root}, {"history", "--revs", "v1..v3", root},
		{"history", "--first-parent", "--source", "directory", root},
		{"history", "--first-parent", "--cache", filepath.Join(root, "cache"), root},
		{"cache", "stats"}, {"cache", "prune", "--cache", t.TempDir()},
		{"cache", "prune", "--cache", t.TempDir(), "--max-bytes", "-1"},
		{"cache", "stats", "--cache", t.TempDir(), "--source", "directory"},
	}
	t.Setenv("DIRCUE_CACHE_DIR", "")
	for _, args := range cases {
		t.Run(strings.Join(args[:min(len(args), 3)], "_"), func(t *testing.T) {
			_, _, err := invoke(args...)
			if err == nil {
				t.Fatalf("accepted %v", args)
			}
		})
	}
}

func TestHistoryRefusesAdditionalUnsafeMetadata(t *testing.T) {
	for _, kind := range []string{"pointer", "common", "symlink", "packed"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			historyGit(t, root)("commit", "--allow-empty", "-qm", "first")
			git := filepath.Join(root, ".git")
			switch kind {
			case "pointer":
				if err := os.Rename(git, git+"-external"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(git, []byte("gitdir: .git-external\n"), 0600); err != nil {
					t.Fatal(err)
				}
			case "common":
				if err := os.WriteFile(filepath.Join(git, "commondir"), []byte(".."), 0600); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				objects := filepath.Join(git, "objects")
				if err := os.Rename(objects, objects+"-link"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(objects+"-link", objects); err != nil {
					t.Skip(err)
				}
			case "packed":
				f, err := os.Create(filepath.Join(git, "packed-refs"))
				if err != nil {
					t.Fatal(err)
				}
				if err = f.Truncate((16 << 20) + 1); err != nil {
					t.Fatal(err)
				}
				if err = f.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if out, _, err := invoke("history", "--first-parent", root); err == nil || out != "" {
				t.Fatal("unsafe metadata accepted")
			}
		})
	}
}

func TestCachePruneCommandAndJSON(t *testing.T) {
	dir := t.TempDir()
	stats, stderr, err := invoke("cache", "stats", "--cache", dir)
	if err != nil {
		t.Fatal(err, stderr)
	}
	var got struct {
		Complete bool `json:"complete"`
		Entries  int  `json:"entries"`
	}
	if json.Unmarshal([]byte(stats), &got) != nil || !got.Complete || got.Entries != 0 {
		t.Fatal(stats)
	}
	out, stderr, err := invoke("cache", "prune", "--cache", dir, "--max-bytes", "0")
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || !got.Complete {
		t.Fatalf("%v %s %s", err, stderr, out)
	}
}

type historyFailWriter struct{}

func (historyFailWriter) Write([]byte) (int, error) { return 0, errors.New("output failed") }

func TestHistoryAndCacheOutputFailures(t *testing.T) {
	root := historyFixtureBoundary(t)
	for _, args := range [][]string{{"history", "--tags", "v*", root}, {"history", "--composition", "--tags", "v*", root}, {"cache", "stats", "--cache", t.TempDir()}, {"cache", "prune", "--cache", t.TempDir(), "--max-bytes", "0"}} {
		var stderr bytes.Buffer
		if err := Execute(context.Background(), args, historyFailWriter{}, &stderr); err == nil {
			t.Fatalf("output error ignored: %v", args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, stderr bytes.Buffer
	if err := Execute(ctx, []string{"history", "--first-parent", root}, &out, &stderr); err == nil {
		t.Fatal("cancelled history succeeded")
	}
}

func TestHistoryEmptyTagSelectionAndNoRepo(t *testing.T) {
	root := historyFixtureBoundary(t)
	out, stderr, err := invoke("history", "--tags", "does-not-match*", root)
	if err != nil || !strings.Contains(out, `"revisions":0`) || !strings.Contains(out, `"status":"complete"`) {
		t.Fatalf("%v %s %s", err, stderr, out)
	}
	if _, _, err = invoke("history", "--first-parent", t.TempDir()); err == nil {
		t.Fatal("missing repo accepted")
	}
	out, stderr, err = invoke("history", "--first-parent", "--max-revisions", "1", root)
	if err != nil || !strings.Contains(out, `"reason":"revision_limit"`) {
		t.Fatalf("%v %s %s", err, stderr, out)
	}
}
