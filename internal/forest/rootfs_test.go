package forest

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestForestReadFSConfinesAndRejectsWrites(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0600)
	os.Mkdir(filepath.Join(dir, "objects"), 0700)
	if err := os.Symlink(outside, filepath.Join(dir, "objects", "escape")); err != nil {
		t.Skip(err)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	f := &forestReadFS{root: r, base: "objects"}
	if _, err := f.Open("escape/secret"); err == nil {
		t.Fatal("opened path outside forest")
	}
	if _, err := f.Open("../secret"); err == nil {
		t.Fatal("escaped scoped metadata directory")
	}
	if _, err := f.Create("new"); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("write allowed: %v", err)
	}
}
func TestGitDirPointerRejectsFinalSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	os.Mkdir(filepath.Join(dir, "repo"), 0700)
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Skip(err)
	}
	os.WriteFile(filepath.Join(dir, "repo", ".git"), []byte("gitdir: ../link\n"), 0600)
	r, _ := os.OpenRoot(dir)
	defer r.Close()
	if _, ok := gitDirForDiscover(r, "repo"); ok {
		t.Fatal("accepted external symlink as gitdir")
	}
}

func TestMissingCommitObjectIsUnknown(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "repo", ".git", "refs", "heads"), 0700)
	os.WriteFile(filepath.Join(dir, "repo", ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0600)
	os.WriteFile(filepath.Join(dir, "repo", ".git", "refs", "heads", "main"), []byte("0123456789012345678901234567890123456789\n"), 0600)
	r, _ := os.OpenRoot(dir)
	defer r.Close()
	d := DiscoverRoots(r, DiscoverOptions{})
	if len(d.Roots) != 1 || d.Roots[0].IdentityStatus != IdentityUnknown || d.Roots[0].IdentityReason != "commit_object_uninspected" {
		t.Fatalf("%+v", d)
	}
}

func TestConfinedPackedCommitMetadata(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	os.Mkdir(repo, 0700)
	run := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, e := c.CombinedOutput(); e != nil {
			t.Fatalf("git %v: %v %s", args, e, out)
		}
	}
	run("init", "-q")
	os.WriteFile(filepath.Join(repo, "file"), []byte("content"), 0600)
	run("add", ".")
	run("-c", "user.name=x", "-c", "user.email=x@invalid", "commit", "-qm", "fixture")
	run("gc", "--prune=now")
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	result := DiscoverRoots(root, DiscoverOptions{})
	if len(result.Roots) != 1 || result.Roots[0].IdentityStatus != IdentityResolved || result.Roots[0].Tree == "" {
		t.Fatalf("packed commit not resolved: %+v", result.Roots)
	}
}
