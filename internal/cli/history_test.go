package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func historyGit(t *testing.T, root string) func(...string) string {
	t.Helper()
	run := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = root
		c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		b, e := c.CombinedOutput()
		if e != nil {
			t.Fatalf("git %v: %v %s", args, e, b)
		}
		return strings.TrimSpace(string(b))
	}
	run("init", "-q")
	run("config", "user.name", "Test")
	run("config", "user.email", "t@example.org")
	return run
}

func TestHistoryTagsColdWarmAndDirectMaps(t *testing.T) {
	root := t.TempDir()
	run := historyGit(t, root)
	for _, x := range []struct{ body, tag string }{{"package main\n", "v1"}, {"package main\nfunc main(){}\n", "v2"}} {
		if e := os.WriteFile(filepath.Join(root, "main.go"), []byte(x.body), 0600); e != nil {
			t.Fatal(e)
		}
		run("add", "main.go")
		run("commit", "-qm", x.tag)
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
		if err := json.Unmarshal([]byte(line), &h); err != nil {
			t.Fatal(err)
		}
		doc, err := mapdoc.UnmarshalStrict(h["map"])
		if err != nil {
			t.Fatal(err)
		}
		b, err := mapdoc.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		directDoc, err := mapdoc.UnmarshalStrict([]byte(direct))
		if err != nil {
			t.Fatal(err)
		}
		want, err := mapdoc.Marshal(directDoc)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != string(want) || len(doc.EffectiveSettings) == 0 {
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

func TestHistorySelectionBarePackedAndShallow(t *testing.T) {
	root := t.TempDir()
	git := historyGit(t, root)
	var commits []string
	for _, tag := range []string{"v2", "v1", "v3", "v4", "v10"} {
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n// "+tag+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "main.go")
		git("commit", "-qm", tag)
		commits = append(commits, git("rev-parse", "HEAD"))
		git("tag", "-a", tag, "-m", tag)
	}
	git("pack-refs", "--all")
	bare := t.TempDir()
	git("clone", "--bare", "-q", root, bare)
	check := func(dir string, want []string, reason string, args ...string) {
		t.Helper()
		command := append([]string{"history", "--composition"}, args...)
		out, stderr, err := invoke(append(command, dir)...)
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, stderr)
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		var names []string
		for _, line := range lines[:len(lines)-1] {
			var row struct {
				Kind, Revision string
				Source         struct{ Commit string }
				Totals         struct{ Files, Lines int }
				Languages      []struct{ Language string }
			}
			if err := json.Unmarshal([]byte(line), &row); err != nil {
				t.Fatal(err)
			}
			if row.Kind != "history_composition" || row.Totals.Files != 1 || row.Totals.Lines != 2 || len(row.Languages) != 1 || row.Languages[0].Language != "Go" {
				t.Fatalf("unexpected composition: %s", line)
			}
			if !slices.Contains(commits, row.Source.Commit) {
				t.Fatalf("unrecognized commit: %s", line)
			}
			names = append(names, row.Revision)
		}
		var coverage struct {
			Kind, Status, Reason string
			Revisions            int
		}
		if err := json.Unmarshal([]byte(lines[len(lines)-1]), &coverage); err != nil {
			t.Fatal(err)
		}
		status := "complete"
		if reason != "" {
			status = "partial"
		}
		if !slices.Equal(names, want) || coverage.Kind != "history_coverage" || coverage.Status != status || coverage.Reason != reason || coverage.Revisions != len(want) {
			t.Fatalf("%v: got %v %+v, want %v %s", args, names, coverage, want, reason)
		}
	}
	for _, dir := range []string{root, bare} {
		check(dir, []string{"v1", "v10"}, "revision_limit", "--tags", "v*", "--max-revisions", "2")
		check(dir, []string{"v1", "v10", "v2", "v3", "v4"}, "", "--tags", "v*", "--max-revisions", "5")
		check(dir, []string{commits[0], commits[2], commits[4]}, "", "--first-parent", "--every", "2")
		check(dir, []string{commits[2], commits[4]}, "revision_limit", "--first-parent", "--every", "2", "--max-revisions", "2")
		check(dir, commits[2:], "", "--first-parent", "--revs", "v1..v10", "--max-revisions", "3")
		check(dir, nil, "", "--first-parent", "--revs", "v1..v1")
		check(dir, nil, "", "--tags", "none*")
	}
	// Even when older objects remain reachable through other refs, never
	// traverse the marked boundary or advertise complete ancestry.
	if err := os.WriteFile(filepath.Join(root, ".git", "shallow"), []byte(commits[3]+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	check(root, commits[3:], "history_unavailable", "--first-parent")
	check(root, commits[4:], "", "--first-parent", "--revs", "HEAD~1..HEAD")
	for _, revs := range []string{"v1..HEAD", "HEAD~2..HEAD", "v2..HEAD~2", "v2..HEAD^^"} {
		check(root, nil, "history_unavailable", "--first-parent", "--revs", revs, "--max-revisions", "1")
	}
	check(root, nil, "history_unavailable", "--first-parent", "--revs", strings.Repeat("1", 40)+"..HEAD")
	shallow := t.TempDir()
	git("clone", "-q", "--depth=1", "--no-local", bare, shallow)
	check(shallow, commits[4:], "history_unavailable", "--first-parent")
}

func TestHistoryRejectsInvalidSelectors(t *testing.T) {
	root := t.TempDir()
	historyGit(t, root)("commit", "--allow-empty", "-qm", "initial")
	for _, args := range [][]string{
		{"--tags", "v*", "--first-parent"}, {"--tags=", "--first-parent"}, {"--revs=", "--first-parent"},
		{"--tags", "["}, {"--tags", "*", "--every", "2"}, {"--first-parent", "--every", "0"},
		{"--first-parent", "--max-revisions", "1001"}, {"--first-parent", "--revs", "HEAD...HEAD"},
		{"--first-parent", "--revs", "HEAD.."}, {"--first-parent", "--revs", "..HEAD"},
	} {
		command := append([]string{"history"}, args...)
		if out, _, err := invoke(append(command, root)...); err == nil || out != "" {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestHistoryEffectiveSettingsAndTagGaps(t *testing.T) {
	root := t.TempDir()
	git := historyGit(t, root)
	git("commit", "--allow-empty", "-qm", "first")
	git("tag", "v1")
	if err := os.WriteFile(filepath.Join(root, ".git", "refs", "tags", "v2"), []byte(strings.Repeat("1", 40)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	settings := []string{"--preset", "low-memory", "--set", "workers=3", "--cpu-limit", "2"}
	out, stderr, err := invoke(append(append([]string{"history", "--tags", "v*"}, settings...), root)...)
	if err != nil {
		t.Fatalf("history: %v %s", err, stderr)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], `"reason":"history_unavailable"`) {
		t.Fatalf("broken tag hidden: %s", out)
	}
	var row struct{ Map json.RawMessage }
	if err := json.Unmarshal([]byte(lines[0]), &row); err != nil {
		t.Fatal(err)
	}
	direct, stderr, err := invoke(append(append([]string{"map", "--source", "git", "--rev", git("rev-parse", "HEAD"), "--json"}, settings...), root)...)
	if err != nil {
		t.Fatalf("direct: %v %s", err, stderr)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(direct)); err != nil {
		t.Fatal(err)
	}
	if compact.String() != string(row.Map) {
		t.Fatal("history and map settings differ")
	}
}

func TestHistoryMetadataLimitsAndSymlinks(t *testing.T) {
	for _, tc := range []struct{ path, body string }{
		{"shallow", "1234\n"}, {"MERGE_HEAD", ""}, {"HEAD", strings.Repeat("H", 4097)}, {"refs/tags/v1", strings.Repeat("x", 4097)}, {"config", strings.Repeat("x", 1<<20+1)}, {"refs/tags/alias", ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			root := t.TempDir()
			historyGit(t, root)("commit", "--allow-empty", "-qm", "first")
			p := filepath.Join(root, ".git", tc.path)
			if tc.body == "" {
				if err := os.Symlink(filepath.Join(root, ".git", "HEAD"), p); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(p, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			if out, _, err := invoke("history", "--first-parent", root); err == nil || out != "" {
				t.Fatalf("unsafe %s accepted", tc.path)
			}
		})
	}
}

func TestHistoryRejectsUnrelatedAndReversedRangesBeforeEmission(t *testing.T) {
	root := t.TempDir()
	git := historyGit(t, root)
	git("commit", "--allow-empty", "-qm", "base")
	git("branch", "side")
	git("commit", "--allow-empty", "-qm", "main")
	git("tag", "end")
	git("checkout", "-q", "side")
	git("commit", "--allow-empty", "-qm", "side")
	for _, revs := range []string{"side..end", "end..side", "HEAD..HEAD^"} {
		out, stderr, err := invoke("history", "--first-parent", "--revs", revs, "--max-revisions", "1", root)
		if err == nil || !strings.Contains(err.Error(), "first-parent ancestor") || out != "" {
			t.Fatalf("range %s: got %q, %s, %v", revs, out, stderr, err)
		}
	}
}
