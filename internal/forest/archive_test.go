package forest

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"testing"
)

func zipContents(t testing.TB, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, err := w.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(content); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func tarContents(t testing.TB, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, name := range names {
		h := tar.Header{Name: name, Mode: 0600, Size: 1}
		if name == "./" {
			h.Typeflag = tar.TypeDir
			h.Size = 0
		}
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size == 1 {
			if _, err := w.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestArchiveMemberAndAggregateLimits(t *testing.T) {
	z := zipContents(t, "many.ts", bytes.Repeat([]byte("x"), 100000))
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for range archiveEntries + 1 {
		if _, err := w.Create("a/"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{z, buf.Bytes()} {
		a := Archive{Format: "zip"}
		inspectArchive(data, &a)
		if a.Status != "partial" || a.Reason != "bomb_limit" {
			t.Fatalf("unbounded zip: %+v", a)
		}
	}
	data := zipContents(t, "a.go", []byte("abc"))
	for _, budget := range []archiveBudget{
		{members: 1, nameBytes: 4, expanded: 2},
		{members: 1, nameBytes: 3, expanded: 3},
		{members: 0, nameBytes: 4, expanded: 3},
	} {
		a := Archive{Format: "zip"}
		budget.inspect(data, &a)
		if a.Status != "partial" || a.Reason != "bomb_limit" || len(a.Members) != 0 {
			t.Fatalf("budget: %+v", a)
		}
	}
}

func TestTarLayoutHintsAndConfinedNames(t *testing.T) {
	for _, tc := range []struct {
		names          []string
		layout, reason string
	}{
		{[]string{"./", "./oci-layout", "./index.json", "./blobs/sha256/object"}, "oci", ""},
		{[]string{"manifest.json", "one/layer.tar"}, "docker", ""},
		{[]string{"manifest.json"}, "", ""},
		{[]string{"./../bad"}, "", "unsafe_member_path"},
		{[]string{"src/../bad"}, "", "unsafe_member_path"},
	} {
		a := Archive{Format: "tar"}
		inspectArchive(tarContents(t, tc.names...), &a)
		if a.LayoutHint != tc.layout || a.Reason != tc.reason || (a.Status == "complete") != (tc.reason == "") {
			t.Fatalf("members %q: %+v", tc.names, a)
		}
	}
	a := Archive{Format: "tar"}
	inspectArchive(nil, &a)
	if a.Status != "partial" {
		t.Fatal("empty file reported as a valid tar")
	}
}

func FuzzArchiveReader(f *testing.F) {
	plain := tarContents(f, "./", "./src/main.py")
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	if _, err := w.Write(plain); err != nil {
		f.Fatal(err)
	}
	if err := w.Close(); err != nil {
		f.Fatal(err)
	}
	f.Add(uint8(0), zipContents(f, "pkg/a.go", []byte("package a")))
	f.Add(uint8(1), plain)
	f.Add(uint8(2), gz.Bytes())
	f.Add(uint8(3), []byte("BZh9"))
	f.Fuzz(func(t *testing.T, format uint8, data []byte) {
		if len(data) > archiveFileBytes {
			t.Skip()
		}
		a := Archive{Format: []string{"zip", "tar", "tar_gzip", "tar_bzip2"}[format%4]}
		inspectArchive(data, &a)
		if len(a.Members) > archiveEntries || (a.Status == "complete") != (a.Reason == "") {
			t.Fatal("invalid archive state")
		}
		var sum int64
		for _, member := range a.Members {
			sum += member.Size
			if !memberPath(member.Path) || member.Size < 0 || sum > archiveExpandedBytes {
				t.Fatal("unconfined archive listing")
			}
		}
	})
}
