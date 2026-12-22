package scanner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExplicitGitSubtreeAndBare(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"src/a.go": "package a\n", "other/x.py": "print(1)\n"})
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	expected := git("rev-parse", "HEAD:src")
	if err := os.WriteFile(filepath.Join(root, "src/a.go"), []byte("not committed"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Scan(context.Background(), filepath.Join(root, "src"), Options{Source: "git", Discovery: true, IncludeFiles: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.Discovery.Source.Tree != expected || len(r.Languages) != 1 || r.Languages[0].Name != "Go" || r.Languages[0].Files[0] != "a.go" {
		t.Fatalf("subtree=%+v", r)
	}
	bare := filepath.Join(t.TempDir(), "bare.git")
	cmd := exec.Command("git", "clone", "--bare", root, bare)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bare clone: %v %s", err, out)
	}
	r, err = Scan(context.Background(), bare, Options{Source: "git", Discovery: true})
	if err != nil || r.Discovery.Source.Mode != "git" {
		t.Fatalf("bare Git: %+v %v", r, err)
	}
	r, err = Scan(context.Background(), bare, Options{Source: "auto", Discovery: true})
	if err != nil || r.Discovery.Source.Mode != "directory" {
		t.Fatalf("auto bare: %+v %v", r, err)
	}
}
func TestGitSourceRejectsImplicitExternalStores(t *testing.T) {
	root, _, _ := gitFixture(t, map[string]string{"a.go": "package a\n"})
	p := filepath.Join(root, ".git", "objects", "info", "alternates")
	if err := os.WriteFile(p, []byte("/outside/objects\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"auto", "git"} {
		_, err := Scan(context.Background(), root, Options{Source: mode})
		if err == nil || !strings.Contains(err.Error(), "alternate") {
			t.Fatalf("%s: %v", mode, err)
		}
	}
	target := t.TempDir()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+filepath.Join(target, "outside")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Scan(context.Background(), dir, Options{Source: "auto"})
	if err == nil || !strings.Contains(err.Error(), "outside scan root") {
		t.Fatalf("external gitdir: %v", err)
	}
}
