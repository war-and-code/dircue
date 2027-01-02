package scanner

import "sync/atomic"

// RunCounters collects logical costs and scheduling measurements. Fields are
// updated atomically. Worker idle time and sampled queue depth vary by run.
// GitReadMetrics tracks physical Git work separately.
//
// Additional deterministic counts (files_enumerated, limit_hits.*) are
// derived from profile.Report.Summary and Report.Warnings after the scan.
type RunCounters struct {
	// WorkerSourceReads and WorkerSourceBytes count bounded worker-phase source
	// reads. Deferred collectors and Git object inflation are separate work.
	WorkerSourceReads atomic.Int64
	WorkerSourceBytes atomic.Int64
	TasksStarted      atomic.Int64
	WorkerIdleNanos   atomic.Int64
	MaxQueueDepth     atomic.Int64
	// FilesContentRead is the number of files whose content was actually
	// fetched from the source for classification and analysis.
	FilesContentRead atomic.Int64
	// BytesRequested is the sum of logical file sizes for files whose content
	// was fetched. For Git sources this is the uncompressed object size; for
	// directory sources this is the stat size. It does not count bytes that
	// were skipped because of vendor rules.
	BytesRequested atomic.Int64
}
