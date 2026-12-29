package factcache

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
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
	name := filepath.Join(s.dir, relativeName(k))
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
	if err := os.Chtimes(filepath.Join(s.dir, relativeName(a)), old, old); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(s.dir, relativeName(b)))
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

func TestReadRejectsForeignOrNoncanonicalEntries(t *testing.T) {
	s := New(t.TempDir())
	k := Key{"observer", "v1", "id", "name", "settings"}
	s.Put(k, 1234)
	name := filepath.Join(s.dir, relativeName(k))
	valid, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{
		bytes.Replace(valid, []byte(`"schema":1`), []byte(`"schema":2`), 1),
		bytes.Replace(valid, []byte(`"value":1234`), []byte(`"value":1230`), 1),
		bytes.Replace(valid, []byte(`"schema":1`), []byte(`"schema":1,"schema":1`), 1),
		append(bytes.Clone(valid), []byte("{}")...),
		bytes.Repeat([]byte("x"), MaxEntryBytes+1),
	} {
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
		var got int
		if s.Get(k, &got) {
			t.Fatalf("unexpected cache hit: %v", got)
		}
	}
}

func TestStatsAndPruneIgnoreForeignFilesAndSymlinkedShards(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	k := Key{Observer: "enry"}
	s.Put(k, 1)
	shard := filepath.Join(dir, k.ID()[:2])
	foreign := filepath.Join(shard, strings.Repeat("0", 62)+".json")
	if err := os.WriteFile(foreign, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	stats := New(alias).Stats()
	if !stats.Complete || stats.Entries != 1 || stats.Bytes == 0 {
		t.Fatalf("%+v", stats)
	}
	pruned, err := New(alias).Prune(0)
	if err != nil || !pruned.Complete || pruned.Bytes != 0 || pruned.Entries != 0 {
		t.Fatalf("%+v %v", pruned, err)
	}
	if data, err := os.ReadFile(foreign); err != nil || string(data) != "unrelated" {
		t.Fatalf("unrelated file changed: %v", err)
	}
	if err := os.Rename(shard, filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other", shard); err != nil {
		t.Fatal(err)
	}
	s.Put(k, 2)
	if _, err := os.Stat(filepath.Join(dir, relativeName(k))); !os.IsNotExist(err) {
		t.Fatalf("wrote via symlinked shard: %v", err)
	}
	if stats := s.Stats(); !stats.Complete || stats.Entries != 0 {
		t.Fatalf("%+v", stats)
	}
}

func TestAdmissionBudgetRollback(t *testing.T) {
	s := New(t.TempDir())
	k := Key{Observer: "a"}
	s.Put(k, 1)
	used := s.used.Load()
	if used == 0 || s.entries.Load() != 1 {
		t.Fatal("missing initial charge")
	}
	next := Key{Observer: "b"}
	if err := os.MkdirAll(filepath.Join(s.dir, relativeName(next)), 0700); err != nil {
		t.Fatal(err)
	}
	s.Put(next, 2)
	if s.used.Load() != used || s.entries.Load() != 1 {
		t.Fatal("failed write retained a charge")
	}
	if err := os.Remove(filepath.Join(s.dir, relativeName(next))); err != nil {
		t.Fatal(err)
	}
	s.used.Store(DefaultMaxStoreBytes - 1)
	s.Put(next, 3)
	s.used.Store(used)
	s.entries.Store(maxEntries)
	s.Put(next, 4)
	var x int
	if s.Get(next, &x) {
		t.Fatalf("admitted despite capacity limits: %d", x)
	}
}

func FuzzCacheEntryDecode(f *testing.F) {
	k := Key{"observer", "v1", "sha256", "filename", "rule"}
	v := json.RawMessage(`123`)
	valid, err := json.Marshal(entry{schema, k, v, checksum(k, v)})
	if err != nil {
		f.Fatal(err)
	}
	f.Add(valid)
	f.Add([]byte("{}"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if decode(data, k) != nil {
			var e entry
			if err := json.Unmarshal(data, &e); err != nil || e.Key != k || e.Schema != schema || e.Checksum != checksum(k, e.Value) {
				t.Fatal("invalid cache hit")
			}
		}
	})
}

func FuzzCacheKeyRoundtrip(f *testing.F) {
	f.Add("observer", "v1", "content", "name", "settings")
	f.Fuzz(func(t *testing.T, observer, version, content, name, settings string) {
		k := Key{observer, version, content, name, settings}
		b, err := json.Marshal(k)
		if err != nil {
			t.Fatal(err)
		}
		var got Key
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{observer, version, content, name, settings} {
			if !utf8.ValidString(field) {
				return
			}
		}
		if k != got {
			t.Fatal("key did not round-trip")
		}
		got.Settings += "!"
		if got.ID() == k.ID() {
			t.Fatal("settings change reused a key")
		}
	})
}

func TestHistoryReusesVerifiedFactsAndBudgetAcrossRevisions(t *testing.T) {
	dir := t.TempDir()
	k := Key{"language", "v1", "sha256", "x.go", "settings"}
	New(dir).Put(k, "Go")
	s := NewHistory(dir)
	var got string
	if !s.Get(k, &got) || got != "Go" {
		t.Fatal("cold history lookup failed")
	}
	if err := os.Remove(filepath.Join(dir, relativeName(k))); err != nil {
		t.Fatal(err)
	}
	got = ""
	if next := s.ForDir(dir); next != s || !next.Get(k, &got) || got != "Go" {
		t.Fatal("history did not retain a verified fact")
	}
	if s.ForDir(t.TempDir()).Get(k, &got) || s.ForDir("") != nil || NewHistory("") != nil {
		t.Fatal("history state leaked into another scope")
	}
}

func BenchmarkCacheHit(b *testing.B) {
	for _, tc := range []struct {
		name  string
		store *Store
	}{{"disk", New(b.TempDir())}, {"history", NewHistory(b.TempDir())}} {
		b.Run(tc.name, func(b *testing.B) {
			k := Key{"language", "v1", "sha256", "main.go", "settings"}
			tc.store.Put(k, "Go")
			for b.Loop() {
				var language string
				if !tc.store.Get(k, &language) || language != "Go" {
					b.Fatal("miss")
				}
			}
		})
	}
}

func TestPruneZeroRemovesEmptyEntries(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		s := New(t.TempDir())
		name := filepath.Join(s.dir, relativeName(Key{Observer: "broken"}))
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if mixed {
			s.Put(Key{Observer: "good"}, 1)
		}
		if err := os.WriteFile(name, nil, 0600); err != nil {
			t.Fatal(err)
		}
		got, err := s.Prune(0)
		if err != nil || !got.Complete || got.Bytes != 0 || got.Entries != 0 {
			t.Fatalf("prune mixed=%v: %+v, %v", mixed, got, err)
		}
	}
}

func TestReplacementChargesOnlyStoredBytes(t *testing.T) {
	s := New(t.TempDir())
	k := Key{Observer: "same"}
	for _, n := range []int{1, 100, 3, 3} {
		s.Put(k, strings.Repeat("a", n))
		got := s.Stats()
		if !got.Complete || got.Entries != 1 || s.entries.Load() != 1 || s.used.Load() != got.Bytes {
			t.Fatalf("stored %+v, charged %d %d", got, s.entries.Load(), s.used.Load())
		}
	}
}
