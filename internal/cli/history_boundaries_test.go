package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func historyFixtureBoundary(t *testing.T) (string, func(...string) string) {
	t.Helper()
	root := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	run("config", "user.name", "Fixture")
	run("config", "user.email", "fixture@example.invalid")
	for i, body := range []string{"package a\n", "package a\nvar A=1\n", "package a\nvar A=2\n"} {
		if err := os.WriteFile(filepath.Join(root, "x.go"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		run("add", "x.go")
		run("-c", "commit.gpgsign=false", "commit", "-qm", body)
		run("tag", []string{"v1", "v2", "v3"}[i])
	}
	return root, run
}
func TestHistorySelectionAndFirstParentBoundaries(t *testing.T) {
	root, run := historyFixtureBoundary(t)
	out, stderr, err := invoke("history", "--first-parent", "--revs", "v1..v3", "--every", "2", root)
	if err != nil {
		t.Fatalf("%v %s", err, stderr)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], `"status":"complete"`) || !strings.Contains(lines[1], `"revisions":1`) {
		t.Fatalf("%s", out)
	}
	run("checkout", "--orphan", "other")
	if err := os.WriteFile(filepath.Join(root, "other.txt"), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", "other.txt")
	run("-c", "commit.gpgsign=false", "commit", "-qm", "other")
	run("tag", "unrelated")
	out, stderr, err = invoke("history", "--first-parent", "--revs", "unrelated..v3", root)
	if err == nil || !strings.Contains(err.Error(), "first-parent ancestor") || out != "" {
		t.Fatalf("%v %s %s", err, stderr, out)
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
	root, _ := historyFixtureBoundary(t)
	cases := [][]string{{"history", root}, {"history", "--tags", "[", root}, {"history", "--tags", "v*", "--first-parent", root}, {"history", "--revs", "v1..v3", root}, {"history", "--first-parent", "--revs", "v1...v3", root}, {"history", "--first-parent", "--every", "0", root}, {"history", "--tags", "v*", "--every", "2", root}, {"history", "--first-parent", "--max-revisions", "1001", root}, {"history", "--first-parent", "--source", "directory", root}, {"history", "--first-parent", "--cache", filepath.Join(root, "cache"), root}, {"cache", "stats"}, {"cache", "prune", "--cache", t.TempDir()}, {"cache", "prune", "--cache", t.TempDir(), "--max-bytes", "-1"}, {"cache", "stats", "--cache", t.TempDir(), "--source", "directory"}}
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
	for _, tc := range []struct {
		name   string
		create func(string) error
	}{{"pointer", func(root string) error {
		return os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: /tmp"), 0600)
	}}, {"common", func(root string) error {
		p := filepath.Join(root, ".git")
		if err := os.MkdirAll(p, 0700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(p, "commondir"), []byte(".."), 0600)
	}}, {"symlink", func(root string) error {
		p := filepath.Join(root, ".git")
		if err := os.MkdirAll(p, 0700); err != nil {
			return err
		}
		return os.Symlink(t.TempDir(), filepath.Join(p, "objects"))
	}}, {"packed", func(root string) error {
		p := filepath.Join(root, ".git")
		if err := os.MkdirAll(p, 0700); err != nil {
			return err
		}
		f, err := os.Create(filepath.Join(p, "packed-refs"))
		if err != nil {
			return err
		}
		defer f.Close()
		return f.Truncate((16 << 20) + 1)
	}}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.name == "common" || tc.name == "packed" {
				git := filepath.Join(root, ".git")
				if err := os.MkdirAll(filepath.Join(git, "objects"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(git, "HEAD"), []byte("ref: refs/heads/main\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := tc.create(root); err != nil {
				t.Skip(err)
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
	root, _ := historyFixtureBoundary(t)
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
	root, _ := historyFixtureBoundary(t)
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
