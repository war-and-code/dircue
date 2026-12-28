package artifacts

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
)

func jarFixture(t testing.TB, entries [][2]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, e := range entries {
		f, err := w.Create(e[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(e[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestJarMetadataAndLimits(t *testing.T) {
	data := jarFixture(t, [][2]string{{"META-INF/MANIFEST.MF", "Manifest-Version: 1.0\nImplementation-Version: 2\nPrivate-Token: secret\n\n"}, {"META-INF/maven/org/a/pom.properties", "groupId=org\nartifactId=a\nversion=2\n"}, {"META-INF/maven/org/b/pom.properties", "groupId=org\nartifactId=b\nversion=3\n"}})
	o := Inspect(context.Background(), "x.bin", int64(len(data)), data)
	if o.Format != "jar" || len(o.Facts) != 7 || o.WithheldFields != 2 || o.Status != "partial" {
		t.Fatalf("observation %+v", o)
	}
	if strings.Contains(fmt.Sprint(o), "secret") {
		t.Fatal("leaked unknown attribute")
	}
	p := Inspect(context.Background(), "x.jar", int64(len(data)), data[:len(data)-1])
	if p.Status != "uninspected" || p.ReadScope != "prefix" {
		t.Fatal(p)
	}
	dup := jarFixture(t, [][2]string{{"META-INF/MANIFEST.MF", "Main-Class: a.A\n\n"}, {"META-INF/MANIFEST.MF", "Main-Class: b.B\n\n"}})
	d := Inspect(context.Background(), "x", int64(len(dup)), dup)
	if d.Status != "partial" || len(d.Facts) != 2 {
		t.Fatal(d)
	}
	bomb := jarFixture(t, [][2]string{{"META-INF/MANIFEST.MF", strings.Repeat("a", maxMetadataBytes+1)}})
	d = Inspect(context.Background(), "x", int64(len(bomb)), bomb)
	if d.Status != "partial" {
		t.Fatal(d)
	}
}
func TestGoInlineMetadata(t *testing.T) {
	var b bytes.Buffer
	header := make([]byte, 120)
	copy(header, []byte("\x7fELF"))
	header[4] = 2
	header[5] = 1
	header[6] = 1
	binary.LittleEndian.PutUint16(header[16:18], 2)
	binary.LittleEndian.PutUint64(header[32:40], 64)
	binary.LittleEndian.PutUint16(header[52:54], 64)
	binary.LittleEndian.PutUint16(header[54:56], 56)
	binary.LittleEndian.PutUint16(header[56:58], 1)
	binary.LittleEndian.PutUint32(header[64:68], 1)
	binary.LittleEndian.PutUint64(header[72:80], 0)
	binary.LittleEndian.PutUint64(header[96:104], 4096)
	b.Write(header)
	b.Write([]byte("\xff Go buildinf:"))
	b.Write([]byte{8, 2})
	b.Write(make([]byte, 16))
	put := func(s string) {
		var tmp [10]byte
		n := binary.PutUvarint(tmp[:], uint64(len(s)))
		b.Write(tmp[:n])
		b.WriteString(s)
	}
	put("go1.24.0")
	put(string([]byte{0x30, 0x77, 0xaf, 0x0c, 0x92, 0x74, 0x08, 0x02, 0x41, 0xe1, 0xc1, 0x07, 0xe6, 0xd6, 0x18, 0xe6}) + "path\texample.org/app\nmod\texample.org/app\tv1.0.0\t\ndep\texample.org/lib\tv2.0.0\t\n" + string([]byte{0xf9, 0x32, 0x43, 0x31, 0x86, 0x18, 0x20, 0x72, 0x00, 0x82, 0x42, 0x10, 0x41, 0x16, 0xd8, 0xf2}))
	data := b.Bytes()
	binary.LittleEndian.PutUint64(data[96:104], uint64(len(data)))
	o := Inspect(context.Background(), "renamed", int64(len(data)), data)
	if o.Format != "go_buildinfo" || o.Status != "complete" || len(o.Facts) != 4 {
		t.Fatalf("%+v", o)
	}
	if o.SHA256 == "" || o.ReadScope != "complete" {
		t.Fatal(o)
	}
}
func TestInvalidAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if o := Inspect(ctx, "a", 1, []byte{1}); o.Status != "uninspected" {
		t.Fatal(o)
	}
	if o := Inspect(context.Background(), "a", 0, []byte{1}); o.Status != "uninspected" {
		t.Fatal(o)
	}
	for n := 0; n < 128; n++ {
		b := bytes.Repeat([]byte{0xff}, n)
		Inspect(context.Background(), "x", int64(n), b)
	}
}
func BenchmarkJAR(b *testing.B) {
	data := jarFixture(b, [][2]string{{"META-INF/MANIFEST.MF", "Main-Class: org.example.App\n\n"}, {"META-INF/maven/org/a/pom.properties", "groupId=org\nartifactId=a\nversion=1\n"}})
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Inspect(context.Background(), "a.jar", int64(len(data)), data)
	}
}

func TestJarIndexClassificationPastMetadataLimit(t *testing.T) {
	entries := make([][2]string, 0, maxMetadataEntries+2)
	for i := 0; i < maxMetadataEntries+1; i++ {
		entries = append(entries, [2]string{fmt.Sprintf("META-INF/maven/g/a%d/pom.properties", i), "version=1\n"})
	}
	entries = append(entries, [2]string{"META-INF/MANIFEST.MF", "Manifest-Version: 1.0\n\n"}, [2]string{"WEB-INF/classes/A.class", "x"})
	data := jarFixture(t, entries)
	o := Inspect(context.Background(), "x", int64(len(data)), data)
	if o.Format != "war" || o.Status != "partial" || strings.Contains(strings.Join(o.Diagnostics, ","), "jar_manifest_absent") {
		t.Fatalf("%+v", o)
	}
}
func TestDuplicateAndUnsafeMetadata(t *testing.T) {
	data := jarFixture(t, [][2]string{{"META-INF/MANIFEST.MF", "Main-Class: a.A\nMain-Class: b.B\nImplementation-Version: secret?token=x\n\n"}, {"META-INF/maven/../a/pom.properties", "version=secret\n"}, {"META-INF/maven/g/a/pom.properties", "version=1\nversion=2\n"}})
	o := Inspect(context.Background(), "x", int64(len(data)), data)
	if o.Status != "partial" || !strings.Contains(strings.Join(o.Diagnostics, ","), "duplicate_metadata_key") || strings.Contains(fmt.Sprint(o.Facts), "secret") {
		t.Fatalf("%+v", o)
	}
}

func TestJarMetadataRequiresManifestAndQualifiedPath(t *testing.T) {
	member := [2]string{"META-INF/maven/g/a/pom.properties", "version=1\n"}
	data := jarFixture(t, [][2]string{member})
	o := Inspect(context.Background(), "x.zip", int64(len(data)), data)
	if o.Status != "unsupported" || len(o.Facts) != 0 {
		t.Fatalf("ordinary ZIP produced JAR facts: %+v", o)
	}
	member[0] = "META-INF/maven/g/a/b/pom.properties"
	data = jarFixture(t, [][2]string{{"META-INF/MANIFEST.MF", "Main-Class: a.A\n\n"}, member})
	o = Inspect(context.Background(), "x.jar", int64(len(data)), data)
	if o.Status != "partial" || len(o.Facts) != 1 || strings.Join(o.Diagnostics, ",") != "unsupported_maven_metadata_path" {
		t.Fatalf("unread Maven metadata reported as absent: %+v", o)
	}
}
