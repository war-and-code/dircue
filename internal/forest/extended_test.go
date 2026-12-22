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
	s := DirtyWorktree(r, ".")
	if s.Modified != 1 || s.Deleted != 1 || s.Untracked != 1 || s.Status != "partial" {
		t.Fatalf("%+v", s)
	}
	if !strings.Contains(strings.Join(s.Reasons, ","), "ignore_rules") {
		t.Fatal(s)
	}
}
