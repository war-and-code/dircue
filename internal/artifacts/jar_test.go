package artifacts

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestManifestDisplayValues(t *testing.T) {
	data := jarFixture(t, [][2]string{
		{"META-INF/MANIFEST.MF", "Implementation-Title: Apache Commons \r\n Lang\r\nSpecification-Title: Apache Commons Lang\r\nImplementation-Version: 3.0 RC1\r\nSpecification-Version: 3.0 GA\r\nMain-Class: bad class\r\nAutomatic-Module-Name: bad name\r\n\r\n"},
		{"META-INF/maven/org/lib/pom.properties", "groupId=bad group\nartifactId=bad artifact\nversion=bad version\n"},
	})
	o := Inspect(t.Context(), "commons.jar", int64(len(data)), data)
	if len(o.Facts) != 4 || o.WithheldFields != 5 || o.Status != "partial" {
		t.Fatal(o)
	}
	want := map[string]string{"implementation-title": "Apache Commons Lang", "specification-title": "Apache Commons Lang", "implementation-version": "3.0 RC1", "specification-version": "3.0 GA"}
	for _, fact := range o.Facts {
		if fact.Kind != "jar_manifest" || want[fact.Name] != fact.Version {
			t.Fatal(fact)
		}
		delete(want, fact.Name)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
	for _, v := range []string{"", " leading", "trailing ", "bad\tname", "bad\u0085name", "bad\u00a0name", "file://data", "bad?query", "bad..path", "bad\\path", "ref@name", strings.Repeat("a", maxValue+1)} {
		var o Observation
		parseManifest([]byte("Implementation-Title: "+v+"\n\n"), &o)
		if len(o.Facts) != 0 || o.WithheldFields != 1 {
			t.Fatalf("expected %q to be withheld: %+v", v, o)
		}
	}
}

func TestJarMetadataExpansionAndDiagnostics(t *testing.T) {
	const manifest = "META-INF/MANIFEST.MF"
	const final = "version=1"
	entries := [][2]string{{manifest, strings.Repeat("\n", maxMetadataBytes-len(final))}}
	for i := 1; i < maxExpandedBytes/maxMetadataBytes; i++ {
		entries = append(entries, [2]string{fmt.Sprintf("META-INF/maven/g/a%d/pom.properties", i), "#" + strings.Repeat("a", maxMetadataBytes-1)})
	}
	last := [2]string{"META-INF/maven/g/last/pom.properties", final}
	exact := jarFixture(t, append(entries, last))
	o := Inspect(t.Context(), "exact.jar", int64(len(exact)), exact)
	if o.Status != "complete" || len(o.Facts) != 1 || o.Facts[0].Version != "1" {
		t.Fatalf("exact budget: %+v", o)
	}
	// Understate the next member's size to fit the few remaining bytes.
	// The ZIP reader can return an error and zero bytes after inflating data.
	entries = append(entries, [2]string{"META-INF/maven/g/bad/pom.properties", strings.Repeat("a", maxMetadataBytes)}, last)
	data := jarFixture(t, entries)
	central := bytes.LastIndex(data, []byte("PK\x01\x02"))
	bad := bytes.LastIndex(data[:central], []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint32(data[bad+24:], uint32(len(final)-1))
	o = Inspect(t.Context(), "invalid.jar", int64(len(data)), data)
	if o.Status != "partial" || len(o.Facts) != 0 || !slices.Contains(o.Diagnostics, "metadata_invalid") || !slices.Contains(o.Diagnostics, "metadata_size_or_method_limit") {
		t.Fatalf("failed expansion did not consume its allowance: %+v", o)
	}
}

func TestJarRepeatedFailuresReportedOnce(t *testing.T) {
	entries := [][2]string{{"META-INF/MANIFEST.MF", "Main-Class: App\n\n"}}
	for i := 0; i < 20; i++ {
		entries = append(entries, [2]string{"META-INF/maven/g/a/pom.properties", "version=secret\n"})
	}
	data := jarFixture(t, entries)
	// Change each properties member's checksum in the central directory.
	offset := bytes.Index(data, []byte("PK\x01\x02")) + 4
	for i := 0; i < 20; i++ {
		next := bytes.Index(data[offset:], []byte("PK\x01\x02"))
		if next < 0 {
			t.Fatal("missing central entry")
		}
		offset += next
		data[offset+16] ^= 1
		offset += 4
	}
	o := Inspect(t.Context(), "duplicate.jar", int64(len(data)), data)
	if o.Status != "partial" || len(o.Facts) != 1 || !slices.Equal(o.Diagnostics, []string{"metadata_invalid", "duplicate_metadata_entry"}) {
		t.Fatal(o)
	}
}
