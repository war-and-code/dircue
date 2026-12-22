// Package factcache stores optional, bounded, self-checking observer facts.
// Cache failures are misses and must never affect a scan's output.
package factcache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

const schema = 1
const MaxEntryBytes = 1 << 20
const DefaultMaxStoreBytes int64 = 1 << 30

// Key identifies the exact pure observer and every input it consumes. Content
// is a verified content address, not a mutable path or a tree-wide assertion.
type Key struct {
	Observer string `json:"observer"`
	Version  string `json:"version"`
	Content  string `json:"content"`
	Path     string `json:"path"`
	Settings string `json:"settings"`
}
type entry struct {
	Schema   int             `json:"schema"`
	Key      Key             `json:"key"`
	Value    json.RawMessage `json:"value"`
	Checksum string          `json:"checksum"`
}
type Store struct {
	dir          string
	once         sync.Once
	used         atomic.Int64
	Hits, Misses atomic.Uint64
}

func New(dir string) *Store {
	if dir == "" {
		return nil
	}
	return &Store{dir: dir}
}
func digest(data []byte) string { v := sha256.Sum256(data); return hex.EncodeToString(v[:]) }
func (k Key) ID() string        { b, _ := json.Marshal(k); return digest(b) }
func checksum(k Key, v json.RawMessage) string {
	b, _ := json.Marshal(struct {
		Key   Key             `json:"key"`
		Value json.RawMessage `json:"value"`
	}{k, v})
	return digest(b)
}

var tempCounter atomic.Uint64

func relativeName(k Key) string { id := k.ID(); return filepath.Join(id[:2], id[2:]+".json") }
func (s *Store) filename(k Key) string {
	id := k.ID()
	return filepath.Join(s.dir, id[:2], id[2:]+".json")
}
func (s *Store) Get(k Key, out any) bool {
	if s == nil {
		return false
	}
	miss := func() bool { s.Misses.Add(1); return false }
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return miss()
	}
	defer root.Close()
	rel := relativeName(k)
	info, err := root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() {
		return miss()
	}
	f, err := root.Open(rel)
	if err != nil {
		return miss()
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxEntryBytes+1))
	if err != nil || len(data) > MaxEntryBytes {
		return miss()
	}
	var e entry
	d := json.NewDecoder(strings.NewReader(string(data)))
	d.DisallowUnknownFields()
	if d.Decode(&e) != nil || d.Decode(new(any)) != io.EOF || e.Schema != schema || e.Key != k || e.Checksum != checksum(e.Key, e.Value) || json.Unmarshal(e.Value, out) != nil {
		return miss()
	}
	s.Hits.Add(1)
	return true
}
func (s *Store) Put(k Key, value any) {
	if s == nil {
		return
	}
	v, err := json.Marshal(value)
	if err != nil || len(v) > MaxEntryBytes/2 {
		return
	}
	data, err := json.Marshal(entry{Schema: schema, Key: k, Value: v, Checksum: checksum(k, v)})
	if err != nil || len(data) > MaxEntryBytes {
		return
	}
	s.once.Do(func() {
		stats := s.Stats()
		if !stats.Complete {
			s.used.Store(DefaultMaxStoreBytes)
		} else {
			s.used.Store(stats.Bytes)
		}
	})
	size := int64(len(data))
	if s.used.Add(size) > DefaultMaxStoreBytes {
		s.used.Add(-size)
		return
	}
	kept := false
	defer func() {
		if !kept {
			s.used.Add(-size)
		}
	}()
	if os.MkdirAll(s.dir, 0700) != nil {
		return
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return
	}
	defer root.Close()
	name := relativeName(k)
	shard := filepath.Dir(name)
	if err = root.Mkdir(shard, 0700); err != nil && !os.IsExist(err) {
		return
	}
	temp := filepath.Join(shard, fmt.Sprintf(".fact-%d-%d", os.Getpid(), tempCounter.Add(1)))
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return
	}
	defer root.Remove(temp)
	if _, err = f.Write(data); err != nil {
		f.Close()
		return
	}
	if f.Close() != nil {
		return
	}
	if root.Rename(temp, name) == nil {
		kept = true
	}

}

// Stats counts only regular cache entry files. Traversal is bounded; complete
// is false when the inspection limit or an I/O error prevents an exact total.
type Stats struct {
	Entries  int   `json:"entries"`
	Bytes    int64 `json:"bytes"`
	Complete bool  `json:"complete"`
}

func (s *Store) Stats() Stats {
	out := Stats{Complete: true}
	if s == nil {
		return out
	}
	seen := 0
	err := filepath.WalkDir(s.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && p == s.dir {
				return nil
			}
			return err
		}
		seen++
		if seen > 100000 {
			return io.ErrShortBuffer
		}
		if d.Type().IsRegular() && entryPath(s.dir, p) {
			info, e := d.Info()
			if e != nil {
				return e
			}
			out.Entries++
			out.Bytes += info.Size()
		}
		return nil
	})
	if err != nil {
		out.Complete = false
	}
	return out
}

// Prune removes oldest regular entry files first, breaking timestamp ties by
// path. It never follows directory symlinks or removes unrecognized files.
func (s *Store) Prune(maxBytes int64) (Stats, error) {
	if s == nil || maxBytes < 0 {
		return Stats{}, os.ErrInvalid
	}
	type item struct {
		name     string
		size     int64
		modified int64
	}
	var files []item
	total := int64(0)
	seen := 0
	err := filepath.WalkDir(s.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && p == s.dir {
				return nil
			}
			return err
		}
		seen++
		if seen > 100000 {
			return io.ErrShortBuffer
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".json") {
			return nil
		}
		if !entryPath(s.dir, p) {
			return nil
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		total += info.Size()
		files = append(files, item{p, info.Size(), info.ModTime().UnixNano()})
		return nil
	})
	if err != nil {
		return Stats{Complete: false}, err
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return Stats{Complete: true}, nil
		}
		return Stats{Complete: false}, err
	}
	defer root.Close()
	sort.Slice(files, func(i, j int) bool {
		if files[i].modified != files[j].modified {
			return files[i].modified < files[j].modified
		}
		return files[i].name < files[j].name
	})
	for _, f := range files {
		if total <= maxBytes {
			break
		}
		rel, e := filepath.Rel(s.dir, f.name)
		if e != nil {
			return Stats{Complete: false}, e
		}
		if err := root.Remove(rel); err != nil {
			return Stats{Complete: false}, err
		}
		total -= f.size
	}
	return s.Stats(), nil
}

func entryPath(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	return len(parts) == 2 && len(parts[0]) == 2 && len(parts[1]) == 67 && strings.HasSuffix(parts[1], ".json") && strings.Trim(parts[0]+strings.TrimSuffix(parts[1], ".json"), "0123456789abcdef") == ""
}
