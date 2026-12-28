package scanner

import (
	"container/heap"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strings"

	"github.com/war-and-code/dircue/internal/declarations"
	"github.com/war-and-code/dircue/internal/resolution"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

// Capture the exact bytes the declaration reader accepts. A second lookup
// could bind a newly edited file to facts from the old one in directory mode.
type resolutionInventory struct {
	cargoNamespaces       bool
	pythonFacts           map[string]declarations.PythonInputFacts
	pools                 map[string]*adapterPool
	adapterLimits         resolution.AdapterLimits
	buildSrc              map[string]bool
	buildSrcLimit         bool
	hasRequirementsRoot   bool
	adapterOmitted        int
	work, omitted         int
	observations          manifestHeap
	configRoots           map[string]bool
	incomplete, heapReady bool
	codes                 map[string][]string
	markerLimit           bool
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
	if !a.markerLimit && v.selectedJob != nil && resolution.Marker(v.path) {
		if !resolution.ValidPath(v.path) || len(a.codes) >= declarations.MaxDocuments {
			// Worker arrival order cannot decide which markers survive a cap.
			a.markerLimit = true
			a.codes = nil
		} else {
			if a.codes == nil {
				a.codes = make(map[string][]string)
			}
			a.codes[v.path] = nil
		}
	}
	a.observeAdapter(v)
	if !resolution.IsInput(v.path) {
		a.observeConfig(v.path)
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
		case size > limit || size == limit && size != c.Size:
			o.Status = "oversize"
		default:
			*o = observedInput(o.Path, c.Size, data, size)
		}
		return data, size, err
	}
}

// Record only the containing directory. Maven configuration can change the
// effective model, and its contents may include credentials or command flags.
func (a *resolutionInventory) observeConfig(name string) {
	if a.configRoots["."] {
		return
	}
	base := path.Base(name)
	switch base {
	case "maven.config", "jvm.config", "extensions.xml", "settings.xml", ".mvn":
	default:
		return
	}
	if declarations.InstalledNPM(name) {
		return
	}
	dir := path.Dir(name)
	if path.Base(dir) == ".mvn" {
		dir = path.Dir(dir)
	} else if base != "settings.xml" && base != ".mvn" {
		return
	}
	if !resolution.ValidPath(name) || len(a.configRoots) >= declarations.MaxDocuments && !a.configRoots[dir] {
		// With no space for another scope, conservatively qualify every unit.
		dir = "."
	}
	if a.configRoots == nil {
		a.configRoots = map[string]bool{}
	}
	a.configRoots[dir] = true
}

func (a *resolutionInventory) hasConfig(name string) bool {
	if len(a.configRoots) == 0 {
		return false
	}
	for i := strings.LastIndexByte(name, '/'); i >= 0; i = strings.LastIndexByte(name, '/') {
		name = name[:i]
		if a.configRoots[name] {
			return true
		}
	}
	return a.configRoots["."]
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
		input := *o
		input.MavenConfig = a.hasConfig(o.Path)
		observations = append(observations, input)
	}
	report := resolution.Build(r, observations, !a.incomplete && a.omitted == 0, a.work)
	report.OmittedManifests = a.omitted
	return report
}
