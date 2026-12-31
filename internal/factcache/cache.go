// Package factcache stores optional, bounded, self-checking observer facts.
// Cache failures are misses and must never affect a scan's output.
package factcache

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	schema                     = 1
	MaxEntryBytes              = 1 << 20
	DefaultMaxStoreBytes int64 = 1 << 30
	maxEntries                 = 100_000
	maxInspected               = 2 * maxEntries
	maxHistoryEntries          = 32_768
	maxHistoryBytes            = 256
	filePrefix                 = "dircue-fact-"
)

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
	dir           string
	once          sync.Once
	used, entries atomic.Int64
	Hits, Misses  atomic.Uint64
	writers       [16]sync.Mutex
	mu            sync.RWMutex
	history       map[string]json.RawMessage
}

func New(dir string) *Store {
	if dir == "" {
		return nil
	}
	return &Store{dir: dir}
}

// NewHistory also retains a bounded set of small, verified facts in memory
// for adjacent revisions. Neither cache is enabled without an explicit path.
func NewHistory(dir string) *Store {
	s := New(dir)
	if s != nil {
		s.history = make(map[string]json.RawMessage)
	}
	return s
}

func (s *Store) remember(name string, value json.RawMessage) {
	if s.history == nil || len(value) > maxHistoryBytes {
		return
	}
	s.mu.Lock()
	if len(s.history) < maxHistoryEntries {
		s.history[name] = value
	}
	s.mu.Unlock()
}

// ForDir reuses the store's accounting across scans only when the caller has
// revalidated the same absolute cache directory.
func (s *Store) ForDir(dir string) *Store {
	if s != nil && dir == s.dir {
		return s
	}
	return New(dir)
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

func relativeName(k Key) string {
	id := k.ID()
	return filepath.Join(id[:2], filePrefix+id[2:]+".json")
}

func (s *Store) Get(k Key, out any) bool {
	if s == nil {
		return false
	}
	miss := func() bool { s.Misses.Add(1); return false }
	rel := relativeName(k)
	if s.history != nil {
		s.mu.RLock()
		value := s.history[rel]
		s.mu.RUnlock()
		if value != nil && json.Unmarshal(value, out) == nil {
			s.Hits.Add(1)
			return true
		}
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return miss()
	}
	defer root.Close()
	if info, err := root.Lstat(filepath.Dir(rel)); err != nil || !info.IsDir() {
		return miss()
	}
	info, err := root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxEntryBytes {
		return miss()
	}
	f, err := root.Open(rel)
	if err != nil {
		return miss()
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxEntryBytes+1))
	if err != nil {
		return miss()
	}
	value := decode(data, k)
	if value == nil || json.Unmarshal(value, out) != nil {
		return miss()
	}
	s.remember(rel, value)
	s.Hits.Add(1)
	return true
}

func decode(data []byte, k Key) json.RawMessage {
	var e entry
	if len(data) > MaxEntryBytes || json.Unmarshal(data, &e) != nil || e.Schema != schema || e.Key != k || e.Checksum != checksum(k, e.Value) {
		return nil
	}
	// Accept only our canonical encoding. Unknown or duplicate fields and
	// trailing data must not turn a damaged entry into a hit.
	canonical, err := json.Marshal(e)
	if err != nil || !bytes.Equal(data, canonical) {
		return nil
	}
	return e.Value
}

func (s *Store) Put(k Key, value any) {
	if s == nil {
		return
	}
	s.once.Do(func() {
		stats := s.Stats()
		if !stats.Complete {
			s.used.Store(DefaultMaxStoreBytes)
		} else {
			s.used.Store(stats.Bytes)
			s.entries.Store(int64(stats.Entries))
		}
	})
	if s.used.Load() >= DefaultMaxStoreBytes || s.entries.Load() >= maxEntries {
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
	name := relativeName(k)
	// Serialize replacements of the same key without blocking other shards.
	lock := &s.writers[strings.IndexByte("0123456789abcdef", name[0])]
	lock.Lock()
	defer lock.Unlock()
	s.remember(name, v)
	s.write(name, data)
}

func (s *Store) write(name string, data []byte) {
	if os.MkdirAll(s.dir, 0700) != nil {
		return
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return
	}
	defer root.Close()
	shard := filepath.Dir(name)
	if err = root.Mkdir(shard, 0700); err != nil {
		if !os.IsExist(err) {
			return
		}
		if info, err := root.Lstat(shard); err != nil || !info.IsDir() {
			return
		}
	}
	var oldSize int64
	info, err := root.Lstat(name)
	if err == nil {
		if !info.Mode().IsRegular() {
			return
		}
		oldSize = info.Size()
	} else if !os.IsNotExist(err) {
		return
	}
	// Reserve growth first. Do not credit shrinking writes until rename
	// succeeds, so concurrent writers cannot spend a failed replacement.
	growth := int64(len(data)) - oldSize
	if growth > 0 && s.used.Add(growth) > DefaultMaxStoreBytes {
		s.used.Add(-growth)
		return
	}
	if info == nil && s.entries.Add(1) > maxEntries {
		s.entries.Add(-1)
		s.used.Add(-growth)
		return
	}
	committed := false
	defer func() {
		if !committed {
			if info == nil {
				s.entries.Add(-1)
			}
			if growth > 0 {
				s.used.Add(-growth)
			}
		} else if growth < 0 {
			s.used.Add(growth)
		}
	}()
	temp := filepath.Join(shard, fmt.Sprintf(".fact-%d-%d", os.Getpid(), tempCounter.Add(1)))
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return
	}
	defer root.Remove(temp)
	_, err = f.Write(data)
	closeErr := f.Close()
	committed = err == nil && closeErr == nil && root.Rename(temp, name) == nil
}

// Stats counts only regular cache entry files. Traversal is bounded; complete
// is false when the inspection limit or an I/O error prevents an exact total.
type Stats struct {
	Entries  int   `json:"entries"`
	Bytes    int64 `json:"bytes"`
	Complete bool  `json:"complete"`
}

type item struct {
	name           string
	size, modified int64
}

// Windows can report "path not found" when an ancestor is a regular
// file. Only an absent path below a directory represents an empty cache.
// Lstat keeps a dangling link from looking like a missing component.
func missingCacheDir(dir string, openErr error) bool {
	if !os.IsNotExist(openErr) {
		return false
	}
	for current := dir; ; {
		info, err := os.Lstat(current)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				info, err = os.Stat(current)
			}
			return current != dir && err == nil && info.IsDir()
		}
		parent := filepath.Dir(current)
		if !os.IsNotExist(err) || parent == current {
			return false
		}
		current = parent
	}
}

func (s *Store) Stats() Stats {
	if s == nil {
		return Stats{Complete: true}
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return Stats{Complete: missingCacheDir(s.dir, err)}
	}
	defer root.Close()
	stats, _ := inspect(root, nil)
	return stats
}

// Only visit the 256 possible shard directories. Read in batches, so the
// inspection bound applies even when one shard contains millions of files.
func inspect(root *os.Root, files *[]item) (Stats, error) {
	var out Stats
	remaining := maxInspected
	for i := range 256 {
		shard := fmt.Sprintf("%02x", i)
		info, err := root.Lstat(shard)
		if os.IsNotExist(err) || err == nil && !info.IsDir() {
			continue
		}
		if err != nil {
			return out, err
		}
		dir, err := root.Open(shard)
		if err != nil {
			return out, err
		}
		err = inspectShard(dir, shard, &remaining, &out, files)
		dir.Close()
		if err != nil {
			return out, err
		}
	}
	out.Complete = true
	return out, nil
}

func inspectShard(dir *os.File, shard string, remaining *int, out *Stats, files *[]item) error {
	for {
		entries, err := dir.ReadDir(256)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		*remaining -= len(entries)
		if *remaining < 0 {
			return errors.New("cache inspection limit exceeded")
		}
		for _, d := range entries {
			if !d.Type().IsRegular() || !entryName(d.Name()) {
				continue
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if info.Size() < 0 || info.Size() > math.MaxInt64-out.Bytes {
				return errors.New("cache size overflow")
			}
			out.Entries++
			out.Bytes += info.Size()
			if files != nil {
				*files = append(*files, item{filepath.Join(shard, d.Name()), info.Size(), info.ModTime().UnixNano()})
			}
		}
	}
}

func entryName(name string) bool {
	id, ok := strings.CutPrefix(name, filePrefix)
	return ok && len(id) == 67 && strings.HasSuffix(id, ".json") && strings.Trim(id[:62], "0123456789abcdef") == ""
}

// Prune removes oldest regular entry files first, breaking timestamp ties by
// path. It never follows directory symlinks or removes unrecognized files.
func (s *Store) Prune(maxBytes int64) (Stats, error) {
	if s == nil || maxBytes < 0 {
		return Stats{}, os.ErrInvalid
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		if missingCacheDir(s.dir, err) {
			return Stats{Complete: true}, nil
		}
		return Stats{}, err
	}
	defer root.Close()
	var files []item
	stats, err := inspect(root, &files)
	if err != nil || maxBytes > 0 && stats.Bytes <= maxBytes {
		return stats, err
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].modified != files[j].modified {
			return files[i].modified < files[j].modified
		}
		return files[i].name < files[j].name
	})
	for _, f := range files {
		if maxBytes > 0 && stats.Bytes <= maxBytes {
			break
		}
		if err := root.Remove(f.name); err != nil {
			return Stats{}, err
		}
		stats.Bytes -= f.size
	}
	return inspect(root, nil)
}
