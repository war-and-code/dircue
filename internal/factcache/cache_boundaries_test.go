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

func TestMissingCacheInventory(t *testing.T) {
	t.Chdir(t.TempDir())
	dir := filepath.Join("new", "cache")
	s := New(dir)
	want := Stats{Complete: true}
	if stats := s.Stats(); stats != want {
		t.Fatalf("missing cache: %+v", stats)
	}
	if stats, err := s.Prune(0); err != nil || stats != want {
		t.Fatalf("prune missing cache: %+v %v", stats, err)
	}
	if _, err := os.Stat("new"); !os.IsNotExist(err) {
		t.Fatalf("inventory created a directory: %v", err)
	}
}

func TestCacheUnavailablePaths(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{blocker, filepath.Join(blocker, "child"), filepath.Join(blocker, "child", "cache")} {
		checkUnavailable(t, p)
	}
}

func checkUnavailable(t *testing.T, p string) {
	t.Helper()
	s := New(p)
	if s.Stats().Complete {
		t.Fatalf("unreadable inventory %q claimed complete", p)
	}
	if _, err := s.Prune(0); err == nil {
		t.Fatalf("unreadable inventory %q pruned", p)
	}
	s.Put(Key{Observer: "x"}, "value")
	var v string
	if s.Get(Key{Observer: "x"}, &v) {
		t.Fatalf("unavailable cache %q hit", p)
	}
}

func TestCacheDanglingLink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "absent"), link); err != nil {
		t.Skip(err)
	}
	checkUnavailable(t, link)
	checkUnavailable(t, filepath.Join(link, "child"))
}

func TestCacheNonregularEntries(t *testing.T) {
	s := New(t.TempDir())
	var v string
	k := Key{Observer: "symlink"}
	file := filepath.Join(s.dir, relativeName(k))
	s.Put(k, "value")
	target := filepath.Join(s.dir, "target")
	if err := os.Rename(file, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, file); err != nil {
		t.Skip(err)
	}
	if s.Get(k, &v) {
		t.Fatal("symlink entry accepted")
	}
	if stat := s.Stats(); !stat.Complete || stat.Entries != 0 {
		t.Fatalf("symlink counted: %+v", stat)
	}
}
