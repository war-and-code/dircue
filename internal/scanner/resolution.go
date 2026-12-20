package scanner

import (
	"container/heap"
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/war-and-code/dircue/internal/declarations"
	"github.com/war-and-code/dircue/internal/resolution"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

// Capture the exact bytes the declaration reader accepts. A second lookup
// could bind a newly edited file to facts from the old one in directory mode.
type resolutionInventory struct {
	work, omitted         int
	observations          manifestHeap
	incomplete, heapReady bool
}

// Keep the same lexical prefix as declaration selection. Delay heap setup
// until the first overflow so ordinary inventories only pay for append.
type manifestHeap []*resolution.InputObservation

func (h manifestHeap) Len() int           { return len(h) }
func (h manifestHeap) Less(i, j int) bool { return h[i].Path > h[j].Path }
func (h manifestHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *manifestHeap) Push(x any)        { *h = append(*h, x.(*resolution.InputObservation)) }
func (h *manifestHeap) Pop() any          { v := (*h)[len(*h)-1]; *h = (*h)[:len(*h)-1]; return v }

func (a *resolutionInventory) observe(v result, maxFileBytes int64) {
	if v.unreadableTree && !declarations.InstalledNPM(v.path) || v.envTree != nil && !declarations.InstalledNPM(v.envTree.Path) {
		a.incomplete = true
	}
	for _, w := range v.warnings {
		if w.Code == "tree_size_limit" {
			a.incomplete = true
		}
	}
	if !resolution.IsInput(v.path) {
		return
	}
	if !resolution.ValidPath(v.path) {
		a.omitted++
		return
	}
	o := v.legacyInput
	if o == nil {
		o = &resolution.InputObservation{Path: v.path, Status: "nonregular"}
	}
	if len(a.observations) < declarations.MaxDocuments {
		a.observations = append(a.observations, o)
	} else {
		if !a.heapReady {
			heap.Init(&a.observations)
			a.heapReady = true
		}
		a.omitted++
		if v.path >= a.observations[0].Path {
			return
		}
		a.observations[0] = o
		heap.Fix(&a.observations, 0)
	}
	if v.legacyInput != nil {
		return
	}
	c := v.declarationFile
	if c == nil || c.Read == nil {
		if v.omission == "file_read_error" || v.omission == "missing_git_object" {
			o.Status = "unreadable"
		}
		return
	}
	o.Status = "uninspected"
	if c.Size > declarations.MaxManifestBytes || maxFileBytes > 0 && c.Size > maxFileBytes {
		o.Status = "oversize"
	}
	read := c.Read
	c.Read = func(ctx context.Context, limit int64) ([]byte, int64, error) {
		data, size, err := read(ctx, limit)
		switch {
		case err != nil:
			o.Status = "unreadable"
		case size >= limit:
			o.Status = "oversize"
		default:
			*o = observedInput(o.Path, c.Size, data, size)
		}
		return data, size, err
	}
}

func observedInput(path string, expected int64, data []byte, size int64) resolution.InputObservation {
	if size != expected || int64(len(data)) != size {
		return resolution.InputObservation{Path: path, Status: "changed"}
	}
	hash := sha256.Sum256(data)
	return resolution.InputObservation{Path: path, Status: "complete", SHA256: hex.EncodeToString(hash[:])}
}

func (a *resolutionInventory) finish(r *declarations.Report) *mapdoc.ResolutionReport {
	observations := make([]resolution.InputObservation, 0, len(a.observations))
	for _, o := range a.observations {
		observations = append(observations, *o)
	}
	report := resolution.Build(r, observations, !a.incomplete && a.omitted == 0, a.work)
	report.OmittedManifests = a.omitted
	return report
}
