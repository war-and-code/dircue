package forest

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"io/fs"
	"strings"
	"testing"
)

func zipContents(t testing.TB, name string, content []byte) []byte {
	t.Helper()
	return zipWithMembers(t, "", zipMember{name, content})
}

type zipMember struct {
	name string
	data []byte
}

func zipWithMembers(t testing.TB, comment string, members ...zipMember) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	if err := w.SetComment(comment); err != nil {
		t.Fatal(err)
	}
	for _, member := range members {
		f, err := w.Create(member.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(member.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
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

func TestZipExpansionBudget(t *testing.T) {
	manifest := zipMember{"META-INF/MANIFEST.MF", []byte("Manifest-Version: 1.0\n")}
	spec := zipMember{"openapi.json", []byte(`{"openapi":"3.1.0","description":"` + strings.Repeat("x", 20<<10) + `"}`)}
	large := zipMember{"schema.xml", bytes.Repeat([]byte(" "), 64<<10)}
	// A large, highly compressible entry still fits when the whole archive
	// stays below 100:1. The other entries alone would not fit this limit.
	filler := zipMember{"data.bin", make([]byte, 1024)}
	for i := 0; i < len(filler.data); i += 2 {
		binary.LittleEndian.PutUint16(filler.data[i:], uint16(i))
	}
	for _, tc := range []struct {
		name     string
		members  []zipMember
		complete bool
	}{
		{"jar", []zipMember{manifest, spec}, true},
		{"grace limit", []zipMember{large}, true},
		{"archive ratio", []zipMember{large, spec, filler}, true},
		{"combined sizes", []zipMember{spec, large}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := zipWithMembers(t, "", tc.members...)
			a := Archive{Format: "jar"}
			inspectArchive(data, &a)
			if tc.complete {
				if a.Status != "complete" || len(a.Members) != len(tc.members) {
					t.Fatalf("%d bytes: %+v", len(data), a)
				}
				for i, m := range a.Members {
					if m.Path != tc.members[i].name || m.Size != int64(len(tc.members[i].data)) {
						t.Fatalf("unexpected member %+v", m)
					}
				}
			} else if a.Status != "partial" || a.Reason != "bomb_limit" || len(a.Members) != 1 {
				t.Fatalf("%d bytes: %+v", len(data), a)
			}
		})
	}
}

func TestZipEndMarkerInComment(t *testing.T) {
	const marker = "PK\x05\x06"
	for _, comment := range []string{
		"contains " + marker + " marker inside comment",
		marker + strings.Repeat("\x00", 18), // matching comment length, wrong directory offset
		marker + strings.Repeat("\x00", 18) + "tail",
		strings.Repeat("a", 65535-22) + marker + strings.Repeat("\xff", 18),
	} {
		data := zipWithMembers(t, comment, zipMember{"src/main.go", []byte("package main")})
		original := bytes.Clone(data)
		a := Archive{Format: "zip"}
		inspectArchive(data, &a)
		if a.Status != "complete" || len(a.Members) != 1 || a.Members[0].Path != "src/main.go" || !bytes.Equal(data, original) {
			t.Errorf("comment length %d: %+v", len(comment), a)
		}
	}
}

func TestZipInvalidIndex(t *testing.T) {
	const invalid = "unsupported_or_invalid_index"
	original := zipContents(t, "a", []byte("x"))
	end := len(original) - 22
	directory := int(binary.LittleEndian.Uint32(original[end+16:]))
	for _, tc := range []struct {
		name   string
		offset int
		value  uint32
		reason string
	}{
		{"truncated comment", end + 20, 1, invalid},
		{"spanning", end + 4, 1, invalid},
		{"directory offset", end + 16, uint32(directory + 1), invalid},
		{"ZIP64", directory + 24, 0xffffffff, invalid},
		{"large declared size", directory + 24, 0xfffffffe, "bomb_limit"},
		{"missing compressed data", directory + 20, 0, "invalid_archive"},
		{"data overlaps directory", directory + 20, uint32(directory), "invalid_archive"},
	} {
		data := bytes.Clone(original)
		if tc.offset == end+20 {
			binary.LittleEndian.PutUint16(data[tc.offset:], uint16(tc.value))
		} else {
			binary.LittleEndian.PutUint32(data[tc.offset:], tc.value)
		}
		a := Archive{Format: "zip"}
		inspectArchive(data, &a)
		if a.Status != "partial" || a.Reason != tc.reason || len(a.Members) > 0 {
			t.Errorf("%s: %+v", tc.name, a)
		}
	}
}

func TestZipRootDirectory(t *testing.T) {
	for _, root := range []string{".", "./"} {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		h := &zip.FileHeader{Name: root}
		if root == "." {
			h.SetMode(fs.ModeDir | 0755)
		}
		if _, err := w.CreateHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Create("./main.py"); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		a := Archive{Format: "zip"}
		inspectArchive(buf.Bytes(), &a)
		if a.Status != "complete" || a.Reason != "" || len(a.Members) != 1 || a.Members[0].Path != "main.py" || a.Members[0].Language != "Python" {
			t.Errorf("root %q: %+v", root, a)
		}
	}
}

func TestZipConfinedNames(t *testing.T) {
	data := zipWithMembers(t, "", zipMember{"./hello.py", nil}, zipMember{"./oci-layout", nil}, zipMember{"./index.json", nil})
	a := Archive{Format: "zip"}
	inspectArchive(data, &a)
	if a.Status != "complete" || a.LayoutHint != "oci" || len(a.Members) != 3 || a.Members[0].Path != "hello.py" || a.Members[0].Language != "Python" {
		t.Errorf("dot prefix: %+v", a)
	}
	for _, name := range []string{"./../bad", "././bad", "./src/./bad", "./src/../bad", ".//bad", "./C:/bad", "./bad\\file", "./bad\nfile"} {
		a := Archive{Format: "zip"}
		inspectArchive(zipContents(t, name, nil), &a)
		if a.Status != "partial" || a.Reason != "unsafe_member_path" || len(a.Members) != 0 {
			t.Errorf("unsafe name %q: %+v", name, a)
		}
	}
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
	f.Add(uint8(0), zipWithMembers(f, "PK\x05\x06"+strings.Repeat("\x00", 18), zipMember{"./a.py", bytes.Repeat([]byte("x"), 20<<10)}))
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
