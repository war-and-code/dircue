package manifestfacts

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func catalogRecords(data []byte) ([]CatalogEntry, string) {
	var f File
	f.observeCatalog(data)
	return f.CatalogEntries, f.CatalogStatus
}

func TestLiteralDefaultCatalogRecords(t *testing.T) {
	source := `[versions]
core = "1.2.3"
[libraries]
foo-bar = "g:a:1"
core = { module = "g:core", version.ref = "core" }
other = { group = "g", name = "other", version = "2" }
managed = { module = "g:managed" }
`
	entries, status := catalogRecords([]byte(source))
	if status != "complete" || len(entries) != 4 {
		t.Fatalf("capture: %s %+v", status, entries)
	}
	if entries[0].Alias != "core" || entries[0].Version != "1.2.3" || entries[1].Alias != "foo.bar" {
		t.Fatalf("normalization/ref: %+v", entries)
	}
	for _, e := range entries {
		if !ValidCatalogEntry(e) {
			t.Fatal(e)
		}
	}
}
func TestCatalogUnsafeAmbiguousAndBounds(t *testing.T) {
	for _, body := range []string{
		"foo='g:a:'\n",
		"foo={module='g:a',version=''}\n",
		"foo-bar='g:a:1'\nfoo_bar='g:b:2'\n",
		"foo={module='g:a',version='token=private-canary'}\n",
		"foo={module='g:a',version='ghp_privatecanary'}\n",
		"foo={module='g:a',version={strictly='1'}}\n",
		"foo={module='g:a',version.ref='missing'}\n",
		"foo='g:a:https://user:private-canary@example.org'\n",
	} {
		entries, status := catalogRecords([]byte("[libraries]\n" + body))
		data, _ := json.Marshal(entries)
		if status != "partial" || len(entries) != 0 || strings.Contains(string(data), "private-canary") {
			t.Fatalf("unsupported capture %s: %s %s", body, status, data)
		}
	}
	var src strings.Builder
	src.WriteString("[libraries]\n")
	for i := 0; i < MaxCatalogEntries+2; i++ {
		fmt.Fprintf(&src, "lib%03d='g:a:1'\n", i)
	}
	entries, status := catalogRecords([]byte(src.String()))
	if status != "partial" || len(entries) != MaxCatalogEntries {
		t.Fatalf("missing per-file bound: %s %d", status, len(entries))
	}
	a, b := New(), New()
	for i := 0; i < 100; i++ {
		a.Observe(fmt.Sprintf("a%03d/gradle/libs.versions.toml", i), "complete", []byte(src.String()))
		b.Observe(fmt.Sprintf("a%03d/gradle/libs.versions.toml", 99-i), "complete", []byte(src.String()))
	}
	first, _ := json.Marshal(a.Result())
	second, _ := json.Marshal(b.Result())
	if string(first) != string(second) {
		t.Fatal("aggregate bound depends on arrival order")
	}
	if !a.catalogLimited {
		t.Fatal("aggregate byte bound not exercised")
	}
	for _, f := range a.Result().Files {
		if len(f.CatalogEntries) != 0 || f.CatalogStatus != "partial" {
			t.Fatal("limited catalog incorrectly retained")
		}
	}
}

func TestCatalogNamedVersionRetained(t *testing.T) {
	entries, status := catalogRecords([]byte("[libraries]\nfoo='g:a:release'\n"))
	if status != "complete" || len(entries) != 1 || entries[0].Version != "release" {
		t.Fatal("valid named version rejected", status, entries)
	}
}
