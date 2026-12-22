package forest

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestArchiveFormatAndLanguageHints(t *testing.T) {
	formats := map[string]string{"a.tar.gz": "tar_gzip", "a.TGZ": "tar_gzip", "a.tar.bz2": "tar_bzip2", "a.tbz2": "tar_bzip2", "a.tar": "tar", "a.jar": "jar", "a.whl": "wheel", "a.nupkg": "nupkg", "a.zip": "zip", "a.tar.xz": "unsupported", "a.tar.zst": "unsupported", "a.7z": "unsupported", "a.txt": ""}
	for name, want := range formats {
		if got := archiveFormat(name); got != want {
			t.Errorf("%s: %q want %q", name, got, want)
		}
	}
	langs := map[string]string{"x.go": "Go", "x.py": "Python", "x.java": "Java", "x.js": "JavaScript", "x.ts": "TypeScript", "x.rs": "Rust", "x.c": "C", "x.cc": "C++", "x.cpp": "C++", "x.cs": "C#", "x.bin": ""}
	for name, want := range langs {
		if got := memberLanguage(name); got != want {
			t.Errorf("%s: %q want %q", name, got, want)
		}
	}
}
func zipFixture(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	file, err := w.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write(content); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestZipIndexInvalidForms(t *testing.T) {
	valid := zipFixture(t, "src/main.go", []byte("package main"))
	if n, ok := safeZipIndex(valid); !ok || n != 1 {
		t.Fatalf("valid index %d %t", n, ok)
	}
	for _, tc := range []struct {
		name   string
		mutate func([]byte)
	}{{"multidisk", func(b []byte) { binary.LittleEndian.PutUint16(b[len(b)-18:], 1) }}, {"count mismatch", func(b []byte) { binary.LittleEndian.PutUint16(b[len(b)-12:], 2) }}, {"bad directory offset", func(b []byte) { binary.LittleEndian.PutUint32(b[len(b)-6:], 0xffffffff) }}, {"bad signature", func(b []byte) { i := bytes.Index(b, []byte{'P', 'K', 1, 2}); b[i] = 'X' }}, {"zip64 size", func(b []byte) {
		i := bytes.Index(b, []byte{'P', 'K', 1, 2})
		binary.LittleEndian.PutUint32(b[i+24:], 0xffffffff)
	}}} {
		t.Run(tc.name, func(t *testing.T) {
			bad := bytes.Clone(valid)
			tc.mutate(bad)
			if _, ok := safeZipIndex(bad); ok {
				t.Fatal("invalid index accepted")
			}
			a := Archive{Format: "zip", Members: []ArchiveMember{}}
			inspectArchive(bad, &a)
			if a.Status == "complete" {
				t.Fatal("invalid archive marked complete")
			}
		})
	}
	if _, ok := safeZipIndex([]byte("short")); ok {
		t.Fatal("short file accepted")
	}
}
func TestArchiveTarGzipAndBoundaries(t *testing.T) {
	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	if err := tw.WriteHeader(&tar.Header{Name: "src/main.c", Mode: 0600, Size: 3}); err != nil {
		t.Fatal(err)
	}
	tw.Write([]byte("abc"))
	tw.Close()
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	gz.Write(raw.Bytes())
	gz.Close()
	a := Archive{Format: "tar_gzip", Members: []ArchiveMember{}}
	inspectArchive(compressed.Bytes(), &a)
	if a.Status != "complete" || len(a.Members) != 1 || a.Members[0].Language != "C" {
		t.Fatalf("%+v", a)
	}
	for _, tc := range []struct {
		format string
		data   []byte
		reason string
	}{{"unsupported", nil, "unsupported_format"}, {"tar_gzip", []byte("bad"), "invalid_archive"}, {"tar_bzip2", []byte("bad"), "invalid_archive"}, {"tar", []byte("bad"), "invalid_archive"}} {
		a := Archive{Format: tc.format, Members: []ArchiveMember{}}
		inspectArchive(tc.data, &a)
		if a.Status == "complete" || a.Reason != tc.reason {
			t.Errorf("%s: %+v", tc.format, a)
		}
	}
	bomb := zipFixture(t, "zeros.bin", make([]byte, 2<<20))
	a = Archive{Format: "zip", Members: []ArchiveMember{}}
	inspectArchive(bomb, &a)
	if a.Reason != "bomb_limit" {
		t.Fatalf("compression ratio ignored: %+v", a)
	}
}
func TestCollectArchivesCancellationExclusionAndLimits(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "excluded"), 0700)
	os.WriteFile(filepath.Join(dir, "excluded", "hidden.zip"), zipFixture(t, "x", []byte("a")), 0600)
	os.WriteFile(filepath.Join(dir, "bad.7z"), []byte("x"), 0600)
	os.WriteFile(filepath.Join(dir, "good.zip"), zipFixture(t, "a.py", []byte("x")), 0600)
	big, err := os.Create(filepath.Join(dir, "huge.tar"))
	if err != nil {
		t.Fatal(err)
	}
	if err = big.Truncate(archiveFileBytes + 1); err != nil {
		t.Fatal(err)
	}
	big.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	got, partial := CollectArchives(context.Background(), root, map[string]bool{"excluded": true})
	if !partial || len(got) != 3 || got[0].Reason != "unsupported_format" || got[1].Status != "complete" || got[2].Reason != "bomb_limit" {
		t.Fatalf("%+v partial=%v", got, partial)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, partial = CollectArchives(ctx, root, nil)
	if !partial || len(got) != 0 {
		t.Fatalf("cancel: %+v %v", got, partial)
	}
}
func TestDirtyReportsUninspectedIndex(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, ".git"), 0700)
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	s := DirtyWorktree(r, ".")
	if s.Status != "partial" || !slicesContains(s.Reasons, "index_unreadable_or_limit") {
		t.Fatal(s)
	}
	os.WriteFile(filepath.Join(dir, ".git", "index"), make([]byte, 12), 0600)
	s = DirtyWorktree(r, ".")
	if !slicesContains(s.Reasons, "index_parse_failed") {
		t.Fatal(s)
	}
	b := make([]byte, 12)
	binary.BigEndian.PutUint32(b[8:], 10001)
	os.WriteFile(filepath.Join(dir, ".git", "index"), b, 0600)
	s = DirtyWorktree(r, ".")
	if !slicesContains(s.Reasons, "index_unreadable_or_limit") {
		t.Fatal(s)
	}
}
func slicesContains(xs []string, want string) bool {
	for _, s := range xs {
		if s == want {
			return true
		}
	}
	return false
}
func TestForestReadFSReadOnlyOperations(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "objects"), 0700)
	os.WriteFile(filepath.Join(dir, "objects", "b"), []byte("b"), 0600)
	os.WriteFile(filepath.Join(dir, "objects", "a"), []byte("a"), 0600)
	os.Mkdir(filepath.Join(dir, "objects", "empty"), 0700)
	r, _ := os.OpenRoot(dir)
	defer r.Close()
	f := &forestReadFS{root: r, base: "objects"}
	entries, err := f.ReadDir(".")
	if err != nil || len(entries) != 3 || entries[0].Name() != "a" {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	empty, err := f.ReadDir("empty")
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty=%v %v", empty, err)
	}
	if _, err = f.Stat("a"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Lstat("a"); err != nil {
		t.Fatal(err)
	}
	child, err := f.Chroot("empty")
	if err != nil || child.Root() != filepath.Join(dir, "objects", "empty") {
		t.Fatalf("chroot %v %v", child, err)
	}
	if _, err = f.Chroot("a"); err == nil {
		t.Fatal("file accepted as root")
	}
	if _, err = f.OpenFile("a", os.O_WRONLY, 0); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if err = f.Rename("a", "b"); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if err = f.Remove("a"); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if err = f.MkdirAll("x", 0700); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if err = f.Symlink("a", "x"); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if _, err = f.TempFile(".", "x"); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	file, err := f.OpenFile("a", os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if !errors.Is(file.Lock(), fs.ErrPermission) || !errors.Is(file.Unlock(), fs.ErrPermission) || !errors.Is(file.Truncate(0), fs.ErrPermission) {
		t.Fatal("mutating or locking operation allowed")
	}
	if _, err = f.Open("/absolute"); err == nil {
		t.Fatal("absolute accepted")
	}
}
func TestRemoteClassificationAndNestedParent(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "team", "repo")
	outside := t.TempDir()
	for _, tc := range []struct {
		value string
		local bool
	}{{"/absolute", true}, {"./repo", true}, {"../repo", true}, {"file:///tmp/x", true}, {"git@example.org:team/repo", false}, {"https://example.org/repo", false}, {"C:/repo", true}, {`\\server\repo`, true}} {
		if got := IsLocalRemoteURL(tc.value); got != tc.local {
			t.Errorf("%q: %v", tc.value, got)
		}
	}
	remote := func(v string) Remote { return Remote{Name: "origin", URL: &v} }
	a := ClassifyRemote(remote("../other"), root, inside)
	if a.URL == nil || *a.URL != "team/other" || a.Kind != "local_path" {
		t.Fatalf("inside %+v", a)
	}
	b := ClassifyRemote(remote(outside), root, inside)
	if b.URL != nil || !b.Redacted {
		t.Fatalf("outside %+v", b)
	}
	c := ClassifyRemote(remote("https://example.org/repo"), root, inside)
	if c.URL == nil || *c.URL != "https://example.org/repo" {
		t.Fatal(c)
	}
	if got := parentRootPath("a/b/c", map[string]bool{"a": true, "a/b": true}); got != "a/b" {
		t.Fatal(got)
	}
	if got := compactStrings([]string{"a", "a", "b", "b"}); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatal(got)
	}
	if got := StripRemoteURL("https://u:secret@example.org/x?q=secret"); strings.Contains(got, "secret") {
		t.Fatal(got)
	}
}

func TestWorkingTreeCountsAndExcludedDirectories(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"repo/src", "repo/.git", "repo/excluded"} {
		if err := os.MkdirAll(filepath.Join(dir, p), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"repo/src/a.c", "repo/src/b.go", "repo/.git/config", "repo/excluded/skip"} {
		if err := os.WriteFile(filepath.Join(dir, p), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("a.c", filepath.Join(dir, "repo/src/link")); err != nil {
		t.Skip(err)
	}
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	counts := CountWorkingTreeFiles(root, "repo", map[string]bool{"repo/excluded": true})
	if counts.Regular != 2 || counts.Symlinks != 1 || counts.Special != 0 {
		t.Fatalf("%+v", counts)
	}
}
func TestGitMetadataBoundaries(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "nested", "gitdir"), 0700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte("[submodule \"lib\"]\npath = src/lib\nurl = ignored\n"), 0600)
	os.WriteFile(filepath.Join(dir, "nested", ".gitmodules"), []byte("[submodule \"tool\"]\npath = tool\n"), 0600)
	os.WriteFile(filepath.Join(dir, "nested", "gitdir", "commondir"), []byte("../shared\n"), 0600)
	os.WriteFile(filepath.Join(dir, "small"), []byte("hello"), 0600)
	r, _ := os.OpenRoot(dir)
	defer r.Close()
	if got := readSubmodulePaths(r, "."); !got["src/lib"] {
		t.Fatal(got)
	}
	if got := readSubmodulePaths(r, "nested"); !got["nested/tool"] {
		t.Fatal(got)
	}
	if got := readSubmodulePaths(r, "missing"); got != nil {
		t.Fatal(got)
	}
	if got := commonDir(r, "nested/gitdir"); got != "nested/shared" {
		t.Fatal(got)
	}
	os.WriteFile(filepath.Join(dir, "nested", "gitdir", "commondir"), []byte("../../../escape"), 0600)
	if got := commonDir(r, "nested/gitdir"); got != "nested/gitdir" {
		t.Fatal(got)
	}
	if data, err := readSmallFile(r, "small", 5); err != nil || string(data) != "hello" {
		t.Fatalf("%q %v", data, err)
	}
	if _, err := readSmallFile(r, "small", 4); err == nil {
		t.Fatal("oversize accepted")
	}
	if !isHexHash(strings.Repeat("a", 40), "sha1") || isHexHash(strings.Repeat("z", 40), "sha1") || isHexHash("short", "sha1") {
		t.Fatal("invalid Git hash validation")
	}
	if got := parentRootPath("one", map[string]bool{}); got != "" {
		t.Fatal(got)
	}
}
func TestOpaqueKindsAndNonGitMarkers(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"mac.app/Contents", "lib.framework", "assets.xcassets", "photo.photoslibrary", "music.musiclibrary", "hg/.hg", "svn/.svn", "missing"} {
		os.MkdirAll(filepath.Join(dir, p), 0700)
	}
	for _, p := range []string{"mac.app/Contents/Info.plist", "lib.framework/Info.plist", "assets.xcassets/Info.plist", "svn/.svn/wc.db"} {
		os.WriteFile(filepath.Join(dir, p), []byte("x"), 0600)
	}
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	for name, want := range map[string]string{"mac.app": "macos_app", "lib.framework": "framework", "assets.xcassets": "asset_catalog", "photo.photoslibrary": "photos_library", "music.musiclibrary": "music_library", "missing": ""} {
		if got := opaqueKind(root, name); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
	if nonGitKind(root, "hg") != RootMercurial || nonGitKind(root, "svn") != RootSVN || nonGitKind(root, "missing") != "" {
		t.Fatal("wrong non-Git marker")
	}
	o := summarizeOpaque(root, "does-not-exist", "unknown", 10)
	if o.Status != "partial" || o.Reason != "read_error" {
		t.Fatal(o)
	}
}

func TestCommitMetadataRejectsMalformedLooseAndPack(t *testing.T) {
	dir := t.TempDir()
	gitdir := filepath.Join(dir, "repo", ".git")
	if err := os.MkdirAll(filepath.Join(gitdir, "objects", "01"), 0700); err != nil {
		t.Fatal(err)
	}
	hash := "0123456789012345678901234567890123456789"
	objectPath := filepath.Join(gitdir, "objects", "01", hash[2:])
	if err := os.WriteFile(objectPath, []byte("not a zlib object"), 0600); err != nil {
		t.Fatal(err)
	}
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	if tree, _, err := readCommitDetails(root, "repo/.git", hash); err == nil || tree != "" {
		t.Fatalf("malformed loose object: tree=%q err=%v", tree, err)
	}
	os.Remove(objectPath)
	packDir := filepath.Join(gitdir, "objects", "pack")
	os.MkdirAll(packDir, 0700)
	os.WriteFile(filepath.Join(packDir, "pack-"+hash+".idx"), []byte("malformed index"), 0600)
	os.WriteFile(filepath.Join(packDir, "pack-"+hash+".pack"), []byte("PACK"), 0600)
	if tree, _, err := readCommitDetails(root, "repo/.git", hash); err == nil || tree != "" {
		t.Fatalf("malformed pack index: tree=%q err=%v", tree, err)
	}
}
