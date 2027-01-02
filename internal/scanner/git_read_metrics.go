package scanner

import (
	"sync/atomic"

	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/cache"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/format/packfile"
)

// GitReadMetrics is an opt-in measurement hook for the maintained Git reader.
// Physical read and cache counters can vary with scheduling and cache state.
// Only the opt-in statistics output includes these measurements.
type GitReadMetrics struct {
	storage     packfile.ReadMetrics
	objectReads atomic.Uint64
}

// GitReadMetricsSnapshot is one observation of GitReadMetrics.
type GitReadMetricsSnapshot struct {
	packfile.ReadMetricsSnapshot
	// ObjectReads counts blob lookup attempts by scanner read lanes, including
	// object cache hits. Metadata and worker/shared buffer hits bypass the lanes.
	ObjectReads uint64 `json:"object_reads"`
}

func (m *GitReadMetrics) Snapshot() GitReadMetricsSnapshot {
	if m == nil {
		return GitReadMetricsSnapshot{}
	}
	return GitReadMetricsSnapshot{ReadMetricsSnapshot: m.storage.Snapshot(), ObjectReads: m.objectReads.Load()}
}

// Reset requires exclusive ownership after the scan has stopped issuing reads.
func (m *GitReadMetrics) Reset() bool {
	if m == nil {
		return true
	}
	if !m.storage.Reset() {
		return false
	}
	m.objectReads.Store(0)
	return true
}

type metricsObjectCache struct {
	cache.Object
	metrics *packfile.ReadMetrics
}

func (c *metricsObjectCache) Put(object plumbing.EncodedObject) {
	c.metrics.RecordObjectCachePut()
	c.Object.Put(object)
}

func (c *metricsObjectCache) Get(hash plumbing.Hash) (plumbing.EncodedObject, bool) {
	object, ok := c.Object.Get(hash)
	c.metrics.RecordObjectCacheGet(ok)
	return object, ok
}
