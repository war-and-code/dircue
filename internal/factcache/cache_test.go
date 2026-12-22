package factcache

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestKeyComponentsAndIntegrity(t *testing.T) {
	s := New(t.TempDir())
	k := Key{"enry-language", "v1", "content", "x.go", "prefix"}
	want := map[string]string{"language": "Go"}
	s.Put(k, want)
	var got map[string]string
	if !s.Get(k, &got) || got["language"] != "Go" {
		t.Fatal(got)
	}
	for _, k2 := range []Key{{"other", k.Version, k.Content, k.Path, k.Settings}, {k.Observer, "v2", k.Content, k.Path, k.Settings}, {k.Observer, k.Version, "other", k.Path, k.Settings}, {k.Observer, k.Version, k.Content, "y.go", k.Settings}, {k.Observer, k.Version, k.Content, k.Path, "other"}} {
		if k.ID() == k2.ID() || s.Get(k2, &got) {
			t.Fatal("key component omitted")
		}
	}
	name := s.filename(k)
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)/2] ^= 1
	if err = os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	if s.Get(k, &got) {
		t.Fatal("corrupt entry hit")
	}
	s.Put(k, want)
	if !s.Get(k, &got) {
		t.Fatal("repair failed")
	}
}
func TestConcurrentWriters(t *testing.T) {
	s := New(t.TempDir())
	k := Key{"observer", "v1", "id", "name", "settings"}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) { defer wg.Done(); s.Put(k, n) }(i)
	}
	wg.Wait()
	var v int
	if !s.Get(k, &v) || v < 0 || v > 7 {
		t.Fatal(v)
	}
}
func TestUnavailableStoreIsNonfatal(t *testing.T) {
	p := t.TempDir() + "/file"
	if err := os.WriteFile(p, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	s := New(p)
	k := Key{Observer: "x"}
	s.Put(k, 1)
	var v int
	if s.Get(k, &v) {
		t.Fatal("unexpected hit")
	}
}

func TestShardSymlinkCannotEscape(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	s := New(dir)
	k := Key{"x", "v", "data", "name", "settings"}
	if err := os.Symlink(outside, filepath.Join(dir, k.ID()[:2])); err != nil {
		t.Fatal(err)
	}
	s.Put(k, 1)
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("outside mutated: %v %v", entries, err)
	}
	var v int
	if s.Get(k, &v) {
		t.Fatal("outside hit")
	}
}
func TestPruneBoundedOldestFirst(t *testing.T) {
	s := New(t.TempDir())
	a, b := Key{Observer: "a"}, Key{Observer: "b"}
	s.Put(a, 1)
	s.Put(b, 2)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(s.filename(a), old, old); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(s.filename(b))
	if err != nil {
		t.Fatal(err)
	}
	stats, err := s.Prune(info.Size())
	if err != nil || !stats.Complete || stats.Bytes > info.Size() {
		t.Fatalf("%+v %v", stats, err)
	}
	var v int
	if s.Get(a, &v) || !s.Get(b, &v) {
		t.Fatal("wrong eviction order")
	}
}
