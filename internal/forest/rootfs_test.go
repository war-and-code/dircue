package forest

import (
	"errors"
	"io/fs"
	"os"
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
