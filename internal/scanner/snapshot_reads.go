package scanner

import (
	"bytes"
	"fmt"
	"os"
	"sync"
)

// The per-scan budget includes a conservative charge for each retained reader
// and pathname. Files beyond any limit follow the ordinary independent reads.
const snapshotSharedFileBytes int64 = 64 << 10
const snapshotSharedBudgetBytes int64 = 16 << 20
const snapshotSharedReaders = 4096

type snapshotReadBudget struct {
	bytes   int64
	readers int
}

// Only the directory walker admits readers, before dispatching jobs.
func (b *snapshotReadBudget) reader(root *os.Root, name string, size, maxFileBytes int64) func(int64) ([]byte, int64, error) {
	if size < 0 || size > snapshotSharedFileBytes || maxFileBytes > 0 && size > maxFileBytes {
		return nil
	}
	cost := size + int64(len(name)) + 256
	if b.readers >= snapshotSharedReaders || cost > snapshotSharedBudgetBytes-b.bytes {
		return nil
	}
	b.readers++
	b.bytes += cost
	state := &snapshotSharedRead{path: name, size: size, source: func(limit int64) ([]byte, int64, error) {
		data, _, size, err := readBoundedSize(root, name, limit-1)
		return data, size, err
	}}
	return state.read
}

type snapshotSharedRead struct {
	mu      sync.Mutex
	path    string
	size    int64
	source  func(int64) ([]byte, int64, error)
	data    []byte
	loaded  bool
	failure error
}

func (s *snapshotSharedRead) read(limit int64) ([]byte, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != nil {
		return nil, 0, s.failure
	}
	if limit < 0 {
		return nil, 0, fmt.Errorf("negative read limit")
	}
	want := min(limit, s.size)
	if s.loaded && int64(len(s.data)) >= want {
		return bytes.Clone(s.data[:want]), s.size, nil
	}
	// One lookahead byte is sufficient to detect growth even when a caller
	// requests a much larger extent than the selected file.
	data, size, err := s.source(min(limit, s.size+1))
	if err == nil && (size != s.size || int64(len(data)) != want || !bytes.HasPrefix(data, s.data)) {
		err = fmt.Errorf("%s changed during profiling", s.path)
	}
	if err != nil {
		s.failure = err
		return nil, 0, err
	}
	s.data, s.loaded = bytes.Clone(data), true
	return data, size, nil
}
