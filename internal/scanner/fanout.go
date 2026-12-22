package scanner

import "github.com/war-and-code/dircue/v2/internal/projects"

// workerReadAheadBytes bounds the optional full-file fan-out per active worker.
// Larger inputs retain the existing classify-then-read behavior.
const workerReadAheadBytes int64 = 1 << 20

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
		if size >= 0 && size <= n.CompleteUpTo && size <= workerReadAheadBytes && size > maxPrefix {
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
	needs := []byteNeed{{PrefixBytes: visible}}
	if opts.Metrics != nil {
		needs = append(needs, byteNeed{CompleteUpTo: opts.Metrics.MaxFileBytes})
	}
	if opts.Structure != nil {
		needs = append(needs, byteNeed{CompleteUpTo: opts.Structure.MaxFileBytes()})
	}
	if opts.MaxFileBytes > 0 {
		visible = min(visible, opts.MaxFileBytes)
	}
	return visible, planWorkerRead(item.size, opts.MaxFileBytes, needs...)
}
