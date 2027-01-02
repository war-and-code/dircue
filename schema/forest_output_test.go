package schema_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/internal/cli"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// TestForestOutputValidatesAgainstSchema validates a real forest document,
// not a hand-built one, so drift between the command and its schema fails.
func TestForestOutputValidatesAgainstSchema(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is needed only to create the fixture repository")
	}
	root := t.TempDir()
	repo := filepath.Join(root, "projects", "app")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("loose\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "HOME="+t.TempDir(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "x"}, {"remote", "add", "origin", root + "/elsewhere"}} {
		cmd := exec.Command(git, args...)
		cmd.Dir, cmd.Env = repo, env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	var out, errOut bytes.Buffer
	if err := cli.Execute(context.Background(), []string{"map", "--forest", "--json", root}, &out, &errOut); err != nil {
		t.Fatalf("forest failed: %v\n%s", err, errOut.String())
	}
	if strings.Contains(out.String(), root) {
		t.Fatal("forest output contains the absolute input path")
	}
	var value any
	if err := json.Unmarshal(out.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	_, compiled := compileExportPair(t, "forest")
	if err := compiled.Validate(value); err != nil {
		t.Fatalf("forest output does not validate: %v\n%s", err, out.String())
	}
	var clean cli.ForestDocument
	if err := json.Unmarshal(out.Bytes(), &clean); err != nil {
		t.Fatal(err)
	}
	if len(clean.Roots) != 1 || clean.Roots[0].WorkingTreeOnlyFiles == nil || *clean.Roots[0].WorkingTreeOnlyFiles != 0 {
		t.Fatalf("clean worktree must report an explicit zero: %+v", clean.Roots)
	}
	// A staged deletion and an unrelated untracked addition must not
	// cancel in worktree accounting, or become an unstaged deletion.
	cmd := exec.Command(git, "rm", "-q", "main.go")
	cmd.Dir, cmd.Env = repo, env
	if result, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, result)
	}
	if err := os.WriteFile(filepath.Join(repo, "new.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := cli.Execute(context.Background(), []string{"map", "--forest", "--forest-details", "--json", root}, &out, &errOut); err != nil {
		t.Fatalf("%v %s", err, &errOut)
	}
	if err := json.Unmarshal(out.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	if err := compiled.Validate(value); err != nil {
		t.Fatal(err)
	}
	var doc cli.ForestDocument
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Roots) != 1 || doc.Roots[0].WorkingTreeOnlyFiles == nil || *doc.Roots[0].WorkingTreeOnlyFiles != 1 || doc.Roots[0].Dirty == nil {
		t.Fatalf("worktree count: %+v", doc.Roots)
	}
	if d := doc.Roots[0].Dirty; d.Staged == nil || d.Staged.Deleted != 1 || d.Deleted != 0 || d.Untracked != 1 {
		t.Fatalf("dirty summary: %+v", d)
	}
}

func TestForestDetailsSchema(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("broken/.git/config", "")
	write("hg/.hg/hgrc", "[paths]\ndefault = https://user:private@host.invalid/name?key=private\n")
	write("svn/.svn/entries", "12")
	write("hidden.app/Info.plist", "plist")
	write("hidden.app/secret.zip", "")
	write("disk.qcow2", "base")
	write("db.sqlite", "SQLite format 3\x00")
	write("bad.zip", "x")
	write("bad.db", "not a database")
	write("node_modules/workspace/demo.py", "")
	var out, stderr bytes.Buffer
	run := func(extra ...string) cli.ForestDocument {
		t.Helper()
		out.Reset()
		args := append([]string{"map", "--forest", "--forest-details", "--json", dir}, extra...)
		if err := cli.Execute(context.Background(), args, &out, &stderr); err != nil {
			t.Fatalf("%v %s", err, &stderr)
		}
		if strings.Contains(out.String(), "private") || strings.Contains(out.String(), "secret.zip") {
			t.Fatal("unexpected private data in output")
		}
		var value any
		if err := json.Unmarshal(out.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		_, schema := compileExportPair(t, "forest")
		if err := schema.Validate(value); err != nil {
			t.Fatal(err)
		}
		var doc cli.ForestDocument
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	doc := run()
	if len(doc.Roots) != 3 || doc.Roots[0].HEAD != "unknown" || doc.Roots[0].WorkingTreeOnlyFiles != nil || doc.Roots[0].Dirty == nil || len(doc.Opaque) != 3 || len(doc.Archives) != 1 || len(doc.EnvironmentTrees) != 1 || doc.Source.Digest != nil || doc.ResidualTotals.Files != 2 || len(doc.Residual.EffectiveSettings) == 0 {
		t.Fatalf("unexpected detail populations: roots=%+v opaque=%+v archives=%+v env=%+v totals=%+v", doc.Roots, doc.Opaque, doc.Archives, doc.EnvironmentTrees, doc.ResidualTotals)
	}
	if len(doc.Roots[1].Remotes) != 1 || doc.Roots[1].Remotes[0].URL == nil || *doc.Roots[1].Remotes[0].URL != "https://host.invalid/name" {
		t.Fatalf("hg remotes: %+v", doc.Roots[1].Remotes)
	}
	limited := run("--budget-files", "1")
	if limited.ResidualTotals != nil {
		t.Errorf("skipped residual inventory reported totals: %+v", limited.ResidualTotals)
	}
	uncollapsed := run("--set", "content.summarize_trees=off")
	if len(uncollapsed.EnvironmentTrees) != 0 || uncollapsed.ResidualTotals.Files != 3 {
		t.Errorf("summary setting ignored: %+v %+v", uncollapsed.EnvironmentTrees, uncollapsed.ResidualTotals)
	}
}

func TestForestUnknownResidualWhenDiscoveryIsIncomplete(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i <= 1000; i++ {
		if err := os.MkdirAll(filepath.Join(dir, fmt.Sprintf("r%04d", i), ".hg"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "unknown.go"), []byte("package unknown"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if err := cli.Execute(t.Context(), []string{"map", "--forest", "--forest-details", "--json", dir}, &out, &stderr); err != nil {
		t.Fatalf("%v %s", err, &stderr)
	}
	var value any
	if err := json.Unmarshal(out.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	_, schema := compileExportPair(t, "forest")
	if err := schema.Validate(value); err != nil {
		t.Fatal(err)
	}
	var doc cli.ForestDocument
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Roots) != 1000 || doc.ResidualTotals != nil || doc.Residual == nil || doc.Residual.Status != mapdoc.CoverageUnknown || len(doc.Residual.Nodes) != 0 {
		t.Fatalf("unexpected omitted residual: roots=%d totals=%+v map=%+v", len(doc.Roots), doc.ResidualTotals, doc.Residual)
	}
	if err := mapdoc.Validate(*doc.Residual); err != nil {
		t.Fatal(err)
	}
	for _, question := range []string{"components", "content", mapdoc.QuestionSourceBinding} {
		if !slices.ContainsFunc(doc.Residual.Coverage, func(q mapdoc.QuestionCoverage) bool {
			return q.Question == question && q.Status == mapdoc.CoverageUnknown && slices.Contains(q.Reasons, "discovery_incomplete")
		}) {
			t.Errorf("%s coverage: %+v", question, doc.Residual.Coverage)
		}
	}
}
