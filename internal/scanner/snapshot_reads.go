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
	mu      sync.Mutex
	bytes   int64
	readers int
}

func (b *snapshotReadBudget) reader(root *os.Root, item job, maxFileBytes int64) func(int64) ([]byte, int64, error) {
	if b == nil || item.size < 0 || item.size > snapshotSharedFileBytes || maxFileBytes > 0 && item.size > maxFileBytes {
		return item.read
	}
	cost := item.size + int64(len(item.path)) + 256
	b.mu.Lock()
	if b.readers >= snapshotSharedReaders || cost > snapshotSharedBudgetBytes-b.bytes {
		b.mu.Unlock()
		return item.read
	}
	b.readers++
	b.bytes += cost
	b.mu.Unlock()
	state := &snapshotSharedRead{root: root, item: item}
	return state.read
}

type snapshotSharedRead struct {
	mu      sync.Mutex
	root    *os.Root
	item    job
	data    []byte
	size    int64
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
	if s.loaded && (int64(len(s.data)) >= limit || int64(len(s.data)) == s.size) {
		return bytes.Clone(s.data[:min(int64(len(s.data)), limit)]), s.size, nil
	}
	var data []byte
	var size int64
	var err error
	if s.item.read != nil {
		data, size, err = s.item.read(limit)
	} else {
		data, _, size, err = readBoundedSize(s.root, s.item.path, limit-1)
	}
	if err != nil {
		s.failure = err
		return nil, 0, err
	}
	if s.loaded && (size != s.size || !bytes.HasPrefix(data, s.data)) {
		s.failure = fmt.Errorf("%s changed during profiling", s.item.path)
		return nil, 0, s.failure
	}
	// An input that grew beyond its selected size does not enter the bounded cache.
	if size == s.item.size && size <= snapshotSharedFileBytes && int64(len(data)) <= size {
		s.data, s.size, s.loaded = bytes.Clone(data), size, true
	}
	return data, size, nil
}
