package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime/metrics"
	"time"

	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/scanner"
)

// statsDoc is the JSON document written to --stats-json PATH.
// It is intentionally separate from every deterministic output format:
// measurements vary with hardware and scheduling, so they must never enter
// the map document or any other content-addressed payload.
type statsDoc struct {
	SchemaVersion      string             `json:"schema_version"`
	Kind               string             `json:"kind"`
	Command            string             `json:"command,omitempty"`
	SourceMode         string             `json:"source_mode,omitempty"`
	DeterministicCosts statsDeterministic `json:"deterministic_costs"`
	Measurements       statsMeasurements  `json:"measurements"`
}

// statsDeterministic contains counters that are identical for the same input
// and settings regardless of worker count. These are safe to use as CI gates.
type statsDeterministic struct {
	FilesEnumerated   int64          `json:"files_enumerated"`
	FilesContentRead  int64          `json:"files_content_read"`
	WorkerSourceReads int64          `json:"worker_source_reads"`
	WorkerSourceBytes int64          `json:"worker_source_bytes"`
	BytesRequested    int64          `json:"bytes_requested"`
	LimitHits         statsLimitHits `json:"limit_hits"`
}

type statsLimitHits struct {
	FileBytes int64 `json:"file_bytes"`
	TreeSize  int64 `json:"tree_size"`
}

// statsMeasurements contains observed, non-deterministic costs.
// Values vary with OS scheduler, CPU load, memory pressure, and hardware.
// Do not gate CI on these values.
type statsMeasurements struct {
	WallTimeNs         int64                           `json:"wall_time_ns"`
	Phases             statsPhases                     `json:"phases,omitempty"`
	PeakHeapInuseBytes uint64                          `json:"peak_heap_inuse_bytes"`
	GCCount            uint64                          `json:"gc_count"`
	PeakRSSBytes       int64                           `json:"peak_rss_bytes,omitempty"`
	Git                *scanner.GitReadMetricsSnapshot `json:"git,omitempty"`
	Workers            *workerMeasurements             `json:"workers,omitempty"`
}

type workerMeasurements struct {
	TasksStarted  int64 `json:"tasks_started"`
	IdleNanos     int64 `json:"idle_ns"`
	MaxQueueDepth int64 `json:"max_queue_depth"`
}

type statsPhases struct {
	ScanNs  int64 `json:"scan_ns"`
	BuildNs int64 `json:"build_ns"`
}

// statsRecorder holds timing state across phases of the map command.
// It is only allocated for --stats and --stats-json.
type statsRecorder struct {
	start    time.Time
	scanEnd  time.Time
	buildEnd time.Time
	samples  [3]metrics.Sample
	gcStart  uint64
	peakHeap uint64
}

func newStatsRecorder() *statsRecorder {
	s := &statsRecorder{
		samples: [3]metrics.Sample{
			{Name: "/gc/cycles/total:gc-cycles"},
			{Name: "/memory/classes/heap/objects:bytes"},
			{Name: "/memory/classes/heap/unused:bytes"},
		},
	}
	metrics.Read(s.samples[:1])
	s.gcStart = s.samples[0].Value.Uint64()
	s.start = time.Now()
	return s
}

func (s *statsRecorder) sample() {
	// Objects plus unused space in their spans is runtime.MemStats.HeapInuse.
	// Read just these metrics and the GC counter without stopping the world.
	metrics.Read(s.samples[:])
	heap := s.samples[1].Value.Uint64() + s.samples[2].Value.Uint64()
	s.peakHeap = max(s.peakHeap, heap)
}

func (s *statsRecorder) endScan() {
	s.scanEnd = time.Now()
	s.sample()
}

func (s *statsRecorder) endBuild() {
	s.buildEnd = time.Now()
	s.sample()
}

// buildStatsDoc assembles the stats document from the report summary,
// run counters, and timing measurements.
func buildStatsDoc(
	cmd string,
	sourceMode string,
	report *profile.Report,
	counters *scanner.RunCounters,
	rec *statsRecorder,
) statsDoc {
	// Deterministic: from report summary (already deterministic) and counters.
	filesEnumerated := report.Summary.ScannedFiles
	var filesContentRead, bytesRequested, workerReads, workerBytes int64
	if counters != nil {
		filesContentRead = counters.FilesContentRead.Load()
		bytesRequested = counters.BytesRequested.Load()
		workerReads = counters.WorkerSourceReads.Load()
		workerBytes = counters.WorkerSourceBytes.Load()
	}
	var fileBytesHits, treeSizeHits int64
	for _, w := range report.Warnings {
		switch w.Code {
		case "file_too_large":
			fileBytesHits++
		case "tree_size_limit":
			treeSizeHits++
		}
	}

	// Measurements: from timing and runtime.
	end := rec.buildEnd
	if end.IsZero() {
		end = time.Now()
		rec.sample()
	}
	wallNs := end.Sub(rec.start).Nanoseconds()
	scanNs := int64(0)
	if !rec.scanEnd.IsZero() {
		scanNs = rec.scanEnd.Sub(rec.start).Nanoseconds()
	}
	buildNs := int64(0)
	if !rec.scanEnd.IsZero() && !rec.buildEnd.IsZero() {
		buildNs = rec.buildEnd.Sub(rec.scanEnd).Nanoseconds()
	}
	return statsDoc{
		SchemaVersion: "1.0.0",
		Kind:          "run-stats",
		Command:       cmd,
		SourceMode:    sourceMode,
		DeterministicCosts: statsDeterministic{
			FilesEnumerated:   filesEnumerated,
			FilesContentRead:  filesContentRead,
			BytesRequested:    bytesRequested,
			WorkerSourceReads: workerReads,
			WorkerSourceBytes: workerBytes,
			LimitHits: statsLimitHits{
				FileBytes: fileBytesHits,
				TreeSize:  treeSizeHits,
			},
		},
		Measurements: statsMeasurements{
			WallTimeNs: wallNs,
			Phases: statsPhases{
				ScanNs:  scanNs,
				BuildNs: buildNs,
			},
			PeakHeapInuseBytes: rec.peakHeap,
			PeakRSSBytes:       peakRSSBytes(),
			GCCount:            rec.samples[0].Value.Uint64() - rec.gcStart,
		},
	}
}

// writeStatsJSON writes the stats document to the given file path.
// It creates or truncates the file. On error it returns a non-nil error
// that callers may log but must not treat as a scan failure.
func writeStatsJSON(path string, doc statsDoc) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("stats-json: create %s: %w", path, err)
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	err = enc.Encode(doc)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("stats-json: write %s: %w", path, err)
	}
	return nil
}
