package scanner

import (
	"bytes"
	"context"
	"sync"

	"github.com/war-and-code/dircue/v2/internal/projects"
)

// WorkerReadAheadBytes bounds the optional full-file fan-out per active worker.
// Larger inputs retain the existing classify-then-read behavior.
const WorkerReadAheadBytes int64 = 1 << 20

type byteNeed struct{ PrefixBytes, CompleteUpTo int64 }

// planWorkerRead chooses the largest admitted need, never their sum. A full
// read is only requested when the selected size fits its consumer's bound and
// the read-ahead ceiling. The per-consumer prefix remains unchanged.
func planWorkerRead(size, ceiling int64, needs ...byteNeed) int64 {
	var maxPrefix int64
	for _, n := range needs {
		if n.PrefixBytes > maxPrefix {
			maxPrefix = n.PrefixBytes
		}
		if size >= 0 && size <= n.CompleteUpTo && size <= WorkerReadAheadBytes && size > maxPrefix {
			maxPrefix = size
		}
	}
	if ceiling > 0 && maxPrefix > ceiling {
		maxPrefix = ceiling
	}
	return maxPrefix
}
func workerReadLimits(item job, opts Options) (visible, read int64) {
	visible = ClassificationBytes
	if len(opts.Detectors) > 0 {
		visible = maxAttributesBytes
	}
	if opts.Projects && projects.IsManifest(item.path) {
		visible = max(visible, projects.MaxManifestBytes)
	}
	var metrics, structure byteNeed
	if opts.Metrics != nil {
		metrics.CompleteUpTo = opts.Metrics.MaxFileBytes
	}
	if opts.Structure != nil {
		structure.CompleteUpTo = opts.Structure.MaxFileBytes()
	}
	if opts.MaxFileBytes > 0 {
		visible = min(visible, opts.MaxFileBytes)
	}
	return visible, planWorkerRead(item.size, opts.MaxFileBytes, byteNeed{PrefixBytes: visible}, metrics, structure)
}

// shareGitRead never widens a request. Only a complete successful read
// populates the slot. Each consumer owns its slice, including detectors that
// might edit a buffer. The job and its deferred candidates share one slot.
func shareGitRead(ctx context.Context, size int64, read func(int64) ([]byte, int64, error)) func(int64) ([]byte, int64, error) {
	var mu sync.Mutex
	var blob []byte
	return func(limit int64) ([]byte, int64, error) {
		mu.Lock()
		defer mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if blob != nil {
			return bytes.Clone(blob[:min(limit, size)]), size, nil
		}
		data, actual, err := read(limit)
		if err == nil && actual == size && int64(len(data)) == size {
			blob = bytes.Clone(data)
		}
		return data, actual, err
	}
}
