package dircuemap_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestScopeEnclosingInputsAndGitRange(t *testing.T) {
	root := t.TempDir()
	writeInventoryFiles(t, root, map[string]string{"Directory.Build.props": "<Project/>", "src/App.csproj": "<Project/>", "other/Other.csproj": "<Project/>", "App.slnx": `<Solution><Project Path="src/App.csproj"/></Solution>`, "README.md": "initial"})
	scope := func(q dircuemap.ScopeRequest) dircuemap.ScopeReport {
		t.Helper()
		r, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{}, q)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, q := range []dircuemap.ScopeRequest{{Subtree: "src"}, {Solution: "App.slnx"}} {
		r := scope(q)
		if len(r.After.Units) != 1 || !slices.ContainsFunc(r.After.Units[0].Inputs, func(in mapdoc.ResolutionInput) bool { return in.Path == "Directory.Build.props" }) || r.After.Source.Digest != nil {
			t.Fatalf("scope %+v: %+v", q, r)
		}
	}
	for _, q := range []dircuemap.ScopeRequest{{}, {Subtree: ".."}, {Solution: "/App.sln"}, {Subtree: "a\\b"}, {Head: "HEAD"}, {Subtree: "src", Solution: "App.slnx"}} {
		if _, err := dircuemap.Scope(t.Context(), root, dircuemap.Options{}, q); err == nil {
			t.Fatalf("accepted %+v", q)
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git fixture unavailable")
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=" + os.DevNull}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, b)
		}
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "base")
	pair := dircuemap.ScopeRequest{Base: "HEAD~1", Head: "HEAD"}
	writeInventoryFiles(t, root, map[string]string{"README.md": "edited"})
	git("commit", "-qam", "readme")
	r := scope(pair)
	if len(r.After.Units)+len(r.Before.Units) != 0 || !slices.Equal(r.ChangedPaths, []string{"README.md"}) {
		t.Fatal("unrelated change selected units")
	}
	if err := os.Remove(filepath.Join(root, "Directory.Build.props")); err != nil {
		t.Fatal(err)
	}
	git("commit", "-qam", "remove shared settings")
	writeInventoryFiles(t, root, map[string]string{"Directory.Build.props": "dirty", "new/Untracked.csproj": "<Project/>"})
	r = scope(pair)
	if len(r.Before.Units) != 2 || len(r.After.Units) != 2 || !slices.Equal(r.ChangedPaths, []string{"Directory.Build.props"}) || r.Before.Source.Commit == r.After.Source.Commit {
		t.Fatalf("lost shared input fanout: %+v", r)
	}
	git("rm", "-q", "src/App.csproj")
	git("commit", "-qm", "remove project")
	r = scope(pair)
	if len(r.Before.Units) != 1 || len(r.After.Units) != 0 {
		t.Fatalf("lost deleted project: %+v", r)
	}
}
