package forest

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func inspectArchive(data []byte, a *Archive) {
	b := newArchiveBudget()
	b.inspect(data, a)
}

func TestExtendedRootsOpaqueAndArchives(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"project/.hg", "svn/.svn", "Thing.app/Contents"} {
		if err := os.MkdirAll(filepath.Join(dir, p), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for p, s := range map[string]string{"svn/.svn/entries": "12", "Thing.app/Contents/Info.plist": "plist", "Thing.app/Contents/payload": "abc"} {
		if err := os.WriteFile(filepath.Join(dir, p), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, _ := z.Create("src/a.go")
	f.Write([]byte("package a"))
	z.Close()
	os.WriteFile(filepath.Join(dir, "app.zip"), b.Bytes(), 0600)
	r, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	d := DiscoverRoots(r, DiscoverOptions{Extended: true})
	if len(d.Roots) != 2 || len(d.Opaque) != 1 || d.Opaque[0].Bytes != 8 {
		t.Fatalf("%+v", d)
	}
	a, partial := CollectArchives(context.Background(), r, map[string]bool{"Thing.app": true})
	if partial || len(a) != 1 || a[0].Status != "complete" || len(a[0].Members) != 1 || a[0].Members[0].Language != "Go" {
		t.Fatalf("%+v %v", a, partial)
	}
}
func TestArchiveRejectsUnsafeAndBomb(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, _ := z.Create("../bad")
	f.Write([]byte("x"))
	z.Close()
	a := Archive{Format: "zip", Members: []ArchiveMember{}}
	inspectArchive(b.Bytes(), &a)
	if a.Status == "complete" || a.Reason != "unsafe_member_path" {
		t.Fatal(a)
	}
	b.Reset()
	w := tar.NewWriter(&b)
	w.WriteHeader(&tar.Header{Name: "src/a.py", Mode: 0600, Size: 2})
	w.Write([]byte("ok"))
	w.Close()
	a = Archive{Format: "tar", Members: []ArchiveMember{}}
	inspectArchive(b.Bytes(), &a)
	if a.Status != "complete" || len(a.Members) != 1 {
		t.Fatal(a)
	}
}
func TestDirtyIndexSummary(t *testing.T) {
	if _, e := exec.LookPath("git"); e != nil {
		t.Skip(e)
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, e := c.CombinedOutput(); e != nil {
			t.Fatalf("%v: %v %s", args, e, out)
		}
	}
	run("init", "-q")
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n"), 0600)
	os.WriteFile(filepath.Join(dir, "b.go"), []byte("package b\n"), 0600)
	run("add", ".")
	run("-c", "user.name=x", "-c", "user.email=x@invalid", "commit", "-qm", "fixture")
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package changed\n"), 0600)
	os.Remove(filepath.Join(dir, "b.go"))
	os.WriteFile(filepath.Join(dir, "new.go"), []byte("package new\n"), 0600)
	r, _ := os.OpenRoot(dir)
	defer r.Close()
	s := DirtyWorktree(context.Background(), r, ".", DirtyOptions{})
	if s.Modified != 1 || s.Deleted != 1 || s.Untracked != 1 || s.Status != "partial" {
		t.Fatalf("%+v", s)
	}
	if !strings.Contains(strings.Join(s.Reasons, ","), "ignore_rules") {
		t.Fatal(s)
	}
}

func TestArchiveRejectsUnsafeDirectoryAndDrivePaths(t *testing.T) {
	for _, name := range []string{"../escape/", "C:/escape.txt", "bad\nname.txt", "./"} {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		_, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
		a := Archive{Format: "zip", Members: []ArchiveMember{}}
		inspectArchive(b.Bytes(), &a)
		if a.Status == "complete" || a.Reason != "unsafe_member_path" {
			t.Errorf("%q accepted: %+v", name, a)
		}
	}
}
func TestOpaqueNonregularSizeIsPartial(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "a.app"), 0700)
	os.WriteFile(filepath.Join(dir, "a.app", "Info.plist"), []byte("x"), 0600)
	if err := os.Symlink("Info.plist", filepath.Join(dir, "a.app", "link")); err != nil {
		t.Skip(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	a := summarizeOpaque(root, "a.app", "macos_app", 100)
	if a.Status != "partial" || a.Reason != "nonregular_entries_unaccounted" {
		t.Fatalf("%+v", a)
	}
}
func TestDirtySeparatesIndexFromWorkingTree(t *testing.T) {
	if _, e := exec.LookPath("git"); e != nil {
		t.Skip(e)
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, e := c.CombinedOutput(); e != nil {
			t.Fatalf("git %v: %v %s", args, e, out)
		}
	}
	run("init", "-q")
	file := filepath.Join(dir, "a.txt")
	os.WriteFile(file, []byte("original"), 0600)
	run("add", ".")
	run("-c", "user.name=x", "-c", "user.email=x@invalid", "commit", "-qm", "fixture")
	os.WriteFile(file, []byte("staged"), 0600)
	run("add", "a.txt")
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	s := DirtyWorktree(context.Background(), root, ".", DirtyOptions{})
	if s.Modified != 0 || !strings.Contains(strings.Join(s.Reasons, ","), "staged_changes") {
		t.Fatalf("staged change misclassified: %+v", s)
	}
	os.WriteFile(file, []byte("unstaged"), 0600)
	s = DirtyWorktree(context.Background(), root, ".", DirtyOptions{})
	if s.Modified != 1 {
		t.Fatalf("unstaged change missed: %+v", s)
	}
}

func TestPartialOpaqueQualifiesDiscovery(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "a.app"), 0700)
	os.WriteFile(filepath.Join(dir, "a.app", "Info.plist"), []byte("x"), 0600)
	os.WriteFile(filepath.Join(dir, "a.app", "other"), []byte("x"), 0600)
	r, _ := os.OpenRoot(dir)
	defer r.Close()
	d := DiscoverRoots(r, DiscoverOptions{Extended: true, EnvTreeCap: 1})
	if !d.Partial || d.PartialReason != "opaque_bundle_incomplete" || len(d.Opaque) != 1 || d.Opaque[0].Status != "partial" {
		t.Fatalf("%+v", d)
	}
}

func TestDirtyRejectsSymlinkEscapeFromWorktree(t *testing.T) {
	if _, e := exec.LookPath("git"); e != nil {
		t.Skip(e)
	}
	outer := t.TempDir()
	repo := filepath.Join(outer, "repo")
	os.MkdirAll(filepath.Join(repo, "sub"), 0700)
	run := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, e := c.CombinedOutput(); e != nil {
			t.Fatalf("git: %v %s", e, out)
		}
	}
	run("init", "-q")
	os.WriteFile(filepath.Join(repo, "sub", "a"), []byte("tracked"), 0600)
	run("add", ".")
	run("-c", "user.name=x", "-c", "user.email=x@invalid", "commit", "-qm", "fixture")
	os.Remove(filepath.Join(repo, "sub", "a"))
	os.Remove(filepath.Join(repo, "sub"))
	os.Mkdir(filepath.Join(outer, "other"), 0700)
	os.WriteFile(filepath.Join(outer, "other", "a"), []byte("foreign"), 0600)
	if e := os.Symlink("../other", filepath.Join(repo, "sub")); e != nil {
		t.Skip(e)
	}
	root, _ := os.OpenRoot(outer)
	defer root.Close()
	s := DirtyWorktree(context.Background(), root, "repo", DirtyOptions{})
	if s.Modified != 0 || !strings.Contains(strings.Join(s.Reasons, ","), "worktree_unreadable") {
		t.Fatalf("escaped worktree or hid omission: %+v", s)
	}
}

func TestOverlappingVCSMarkersYieldOneRoot(t *testing.T) {
	if _, e := exec.LookPath("git"); e != nil {
		t.Skip(e)
	}
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	os.Mkdir(repo, 0700)
	c := exec.Command("git", "init", "-q")
	c.Dir = repo
	if out, e := c.CombinedOutput(); e != nil {
		t.Fatalf("git: %v %s", e, out)
	}
	os.Mkdir(filepath.Join(repo, ".hg"), 0700)
	r, _ := os.OpenRoot(dir)
	defer r.Close()
	d := DiscoverRoots(r, DiscoverOptions{Extended: true})
	if len(d.Roots) != 1 || d.Roots[0].Kind != RootGitWorktree {
		t.Fatalf("duplicate or wrong root: %+v", d.Roots)
	}
}
