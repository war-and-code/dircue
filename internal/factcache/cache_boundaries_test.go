package factcache

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCacheRejectsForeignAndMalformedEntries(t *testing.T) {
	k := Key{Observer: "o", Version: "v", Content: "hash", Path: "a.go", Settings: "s"}
	s := New(t.TempDir())
	s.Put(k, "original")
	name := filepath.Join(s.dir, relativeName(k))
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var e entry
	if err = json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{"truncated": raw[:len(raw)/2], "trailing": append(append([]byte{}, raw...), []byte(` {}`)...), "oversize": []byte(strings.Repeat(" ", MaxEntryBytes+1)), "foreign": func() []byte { v := e; v.Schema++; b, _ := json.Marshal(v); return b }(), "wrong-key": func() []byte {
		v := e
		v.Key.Path = "other"
		v.Checksum = checksum(v.Key, v.Value)
		b, _ := json.Marshal(v)
		return b
	}(), "wrong-value-type": func() []byte {
		v := e
		v.Value = json.RawMessage(`{"bad":true}`)
		v.Checksum = checksum(v.Key, v.Value)
		b, _ := json.Marshal(v)
		return b
	}()}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(s.dir, relativeName(k)), body, 0600); err != nil {
				t.Fatal(err)
			}
			var got string
			if s.Get(k, &got) {
				t.Fatalf("accepted %s", name)
			}
		})
	}
}
func TestCacheBoundsAndPrunePreserveForeignFiles(t *testing.T) {
	var disabled *Store
	var value string
	disabled.Put(Key{}, 1)
	if disabled.Get(Key{}, &value) || !disabled.Stats().Complete {
		t.Fatal("nil store")
	}
	if _, err := disabled.Prune(0); err == nil {
		t.Fatal("nil prune")
	}
	if New("") != nil {
		t.Fatal("empty path enabled cache")
	}
	dir := t.TempDir()
	s := New(dir)
	if _, err := s.Prune(-1); err == nil {
		t.Fatal("negative target accepted")
	}
	s.Put(Key{Observer: "large"}, strings.Repeat("x", MaxEntryBytes))
	if s.Stats().Entries != 0 {
		t.Fatal("oversized value stored")
	}
	s.Put(Key{Observer: "unsupported"}, func() {})
	if s.Stats().Entries != 0 {
		t.Fatal("unmarshalable value stored")
	}
	foreign := filepath.Join(dir, "notes.json")
	if err := os.WriteFile(foreign, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	k := Key{Observer: "valid"}
	s.Put(k, "value")
	stats, err := s.Prune(0)
	if err != nil || !stats.Complete || stats.Entries != 0 {
		t.Fatalf("%+v %v", stats, err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatal("foreign file removed")
	}
	s.once.Do(func() {})
	s.used.Store(DefaultMaxStoreBytes)
	s.Put(Key{Observer: "full"}, "value")
	if _, err := os.Stat(filepath.Join(dir, relativeName(Key{Observer: "full"}))); !os.IsNotExist(err) {
		t.Fatalf("quota did not block write: %v", err)
	}
}

func TestCacheUnavailablePathsAndNonregularEntries(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	s := New(filepath.Join(blocker, "child"))
	if s.Stats().Complete {
		t.Fatal("unreadable inventory claimed complete")
	}
	if _, err := s.Prune(0); err == nil {
		t.Fatal("unreadable inventory pruned")
	}
	s.Put(Key{Observer: "x"}, "value")
	var v string
	if s.Get(Key{Observer: "x"}, &v) {
		t.Fatal("unavailable cache hit")
	}
	s = New(dir)
	k := Key{Observer: "symlink"}
	file := filepath.Join(s.dir, relativeName(k))
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(blocker, file); err != nil {
		t.Skip(err)
	}
	if s.Get(k, &v) {
		t.Fatal("symlink entry accepted")
	}
	if stat := s.Stats(); !stat.Complete || stat.Entries != 0 {
		t.Fatalf("symlink counted: %+v", stat)
	}
}
