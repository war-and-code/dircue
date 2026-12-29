package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestMapGitLayoutCoverage(t *testing.T) {
	root := t.TempDir()
	run := historyGit(t, root)
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	for file, data := range map[string]string{
		".gitattributes": "*.foo linguist-language=Python linguist-detectable=true\n",
		"sub/a.foo":      "print(1)\n",
		"sub/a.go":       "package a\n",
	} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("add", ".")
	run("commit", "-qm", "initial")
	commit, tree := run("rev-parse", "HEAD"), run("rev-parse", "HEAD:sub")
	read := func(t *testing.T, path string, args ...string) (mapdoc.Document, string) {
		t.Helper()
		out, stderr, err := invoke(append(append([]string{"map", "--json"}, args...), path)...)
		if err != nil {
			t.Fatalf("map %v: %v %s", args, err, stderr)
		}
		d, err := mapdoc.UnmarshalStrict([]byte(out))
		if err != nil {
			t.Fatal(err)
		}
		return d, stderr
	}
	checkPartial := func(t *testing.T, d mapdoc.Document, stderr, reason string) {
		t.Helper()
		qualified := func(c mapdoc.Coverage) bool {
			return c.Status == mapdoc.CoveragePartial && slices.Contains(c.Reasons, reason)
		}
		if !strings.Contains(stderr, reason) || d.Status != mapdoc.CoveragePartial || !slices.ContainsFunc(d.Coverage, func(q mapdoc.QuestionCoverage) bool {
			return q.Question == "content" && qualified(q.Coverage)
		}) {
			t.Errorf("missing %s: %s %+v", reason, stderr, d.Coverage)
		}
		for _, n := range d.Nodes {
			if n.Properties["role"] == "language_population" && !qualified(n.Coverage) {
				t.Errorf("%s missing %s: %+v", n.Name, reason, n.Coverage)
			}
		}
	}

	t.Run("subtree", func(t *testing.T) {
		full, _ := read(t, root)
		if !slices.ContainsFunc(full.Nodes, func(n mapdoc.Node) bool { return n.Properties["language"] == "Python" }) {
			t.Fatal("root attribute did not apply")
		}
		for _, flags := range [][]string{{"--source", "git"}, {"--tree", tree}, {"--source", "git", "--tree-size", "1"}} {
			d, stderr := read(t, sub, flags...)
			checkPartial(t, d, stderr, "git_subtree_ancestor_attributes_uninspected")
			if d.Source.Tree != tree || !slices.ContainsFunc(d.Coverage, func(q mapdoc.QuestionCoverage) bool {
				return q.Question == "source_binding" && q.Status == mapdoc.CoverageComplete
			}) {
				t.Errorf("lost exact source: %+v", d.Source)
			}
			if !slices.Contains(flags, "--tree-size") && !slices.ContainsFunc(d.Nodes, func(n mapdoc.Node) bool { return n.Properties["language"] == "Go" }) {
				t.Error("missing Go population")
			}
		}
	})
	t.Run("bare", func(t *testing.T) {
		bare := filepath.Join(t.TempDir(), "bare.git")
		run("clone", "-q", "--bare", root, bare)
		for _, flags := range [][]string{nil, {"--tree-size", "1"}} {
			d, stderr := read(t, bare, flags...)
			checkPartial(t, d, stderr, "git_bare_directory")
			if d.Source.Mode != "directory" || !strings.Contains(stderr, "--source git") {
				t.Errorf("bare auto: %+v %s", d.Source, stderr)
			}
		}
		for _, mode := range []string{"directory", "git"} {
			d, stderr := read(t, bare, "--source", mode)
			if d.Source.Mode != mode || mode == "git" && d.Source.Commit != commit || strings.Contains(stderr, "git_bare_directory") {
				t.Errorf("bare %s: %+v %s", mode, d.Source, stderr)
			}
		}
	})
	for _, layout := range []string{"linked", "submodule"} {
		t.Run(layout, func(t *testing.T) {
			checkout := filepath.Join(t.TempDir(), layout)
			if layout == "linked" {
				run("worktree", "add", "-q", "--detach", checkout)
			} else {
				// Reproduce an absorbed submodule's relative gitdir pointer
				// without relying on Git's file transport policy.
				run("clone", "-q", root, checkout)
				if err := os.Rename(filepath.Join(checkout, ".git"), filepath.Join(filepath.Dir(checkout), "metadata")); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(checkout, ".git"), []byte("gitdir: ../metadata\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			out, _, err := invoke("map", "--json", checkout)
			if err == nil || out != "" || !strings.Contains(err.Error(), "--source git") || strings.Contains(err.Error(), root) || strings.Contains(err.Error(), filepath.Dir(checkout)) {
				t.Errorf("auto: %v", err)
			}
			d, _ := read(t, checkout, "--source", "git")
			if d.Source.Commit != commit {
				t.Fatalf("explicit Git source: %+v", d.Source)
			}
			if _, _, err := invoke("map", "scope", "--subtree", ".", checkout); err == nil || strings.Contains(err.Error(), "--source git") {
				t.Errorf("scoped scan should keep its boundary without suggesting an override: %v", err)
			}
		})
	}
}
