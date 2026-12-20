package scanner

import (
	"container/heap"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/internal/declarations"
	"github.com/war-and-code/dircue/internal/profile"
	"github.com/war-and-code/dircue/internal/resolution"
)

const adapterBytes = 16 << 20

type adapterObservation struct {
	file                       resolution.AdapterFile
	selected                   *job
	auxiliary, evicted, legacy bool
}

// Prefer actual manifests and configuration over text that might be included.
// On overflow retain the same lexical prefix regardless of worker order.
type adapterHeap []*adapterObservation

func (h adapterHeap) Len() int           { return len(h) }
func (h adapterHeap) Less(i, j int) bool { return adapterAfter(h[i], h[j]) }
func (h adapterHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *adapterHeap) Push(x any)        { *h = append(*h, x.(*adapterObservation)) }
func (h *adapterHeap) Pop() any          { v := (*h)[len(*h)-1]; *h = (*h)[:len(*h)-1]; return v }
func adapterAfter(x, y *adapterObservation) bool {
	if x.auxiliary != y.auxiliary {
		return x.auxiliary
	}
	return x.file.Path > y.file.Path
}

func (a *resolutionInventory) omitAdapter(name string) {
	a.incomplete = true
	if resolution.AdapterManifest(name) {
		a.omitted++
	}
}

func (a *resolutionInventory) observeAdapter(v result) {
	if !resolution.IsAdapterInput(v.path) && !resolution.IsGradleInput(v.path) || declarations.InstalledNPM(v.path) {
		return
	}
	if !resolution.ValidPath(v.path) {
		a.omitAdapter(v.path)
		return
	}
	text, root := resolution.RequirementsPath(v.path)
	o := &adapterObservation{file: resolution.AdapterFile{Path: v.path, Status: "nonregular"}, selected: v.selectedJob, auxiliary: text && !root}
	// The optional combined Projects scan parses JVM and MSBuild inputs in
	// workers. On overflow, qualify the whole set rather than whichever worker
	// happened to arrive last. Declaration callbacks below run in path order.
	if c := v.declarationFile; c != nil && c.Legacy != nil {
		o.legacy = true
		o.selected = nil
		if !a.legacyLimit && int64(len(v.legacyAdapter)) > adapterBytes-a.bytes {
			a.legacyLimit = true
			a.bytes = 0
			for _, prev := range a.adapters {
				if prev.legacy {
					prev.file = resolution.AdapterFile{Path: prev.file.Path, Status: "adapter_limit"}
				}
			}
		}
		if a.legacyLimit {
			o.file.Status = "adapter_limit"
		} else {
			a.captureAdapter(&o.file, v.legacyAdapter, c.Size, int64(len(v.legacyAdapter)), declarations.MaxManifestBytes+1, nil)
		}
	}
	if len(a.adapters) < declarations.MaxDocuments {
		a.adapters = append(a.adapters, o)
	} else {
		if !a.adapterHeapReady {
			heap.Init(&a.adapters)
			a.adapterHeapReady = true
		}
		dropped := o
		if adapterAfter(a.adapters[0], o) {
			dropped = a.adapters[0]
			a.adapters[0] = o
			heap.Fix(&a.adapters, 0)
		}
		if !dropped.auxiliary {
			a.omitAdapter(dropped.file.Path)
		}
		if dropped == o {
			return
		}
		dropped.evicted = true
	}
	if v.omission == "file_read_error" || v.omission == "missing_git_object" {
		o.file.Status = "unreadable"
		o.selected = nil
	}
	if o.selected == nil {
		return
	}
	o.file.Status = "uninspected"
	if o.selected.size > declarations.MaxManifestBytes {
		o.file.Status = "oversize"
	}
	// Reuse the declaration reader's bytes. A skipped manifest must not
	// acquire a newer, apparently complete identity in a subsequent read.
	if c := v.declarationFile; v.declarationSelected && c != nil && c.Read != nil {
		o.selected = nil
		read := c.Read
		c.Read = func(ctx context.Context, limit int64) ([]byte, int64, error) {
			data, size, err := read(ctx, limit)
			if !o.evicted {
				a.captureAdapter(&o.file, data, c.Size, size, limit, err)
			}
			return data, size, err
		}
	}
}

func (a *resolutionInventory) captureAdapter(f *resolution.AdapterFile, data []byte, expected, size, limit int64, err error) {
	switch {
	case err != nil:
		f.Status = "unreadable"
	case size >= limit:
		f.Status = "oversize"
	case size != expected || size != int64(len(data)):
		f.Status = "changed"
	case size > adapterBytes-a.bytes:
		f.Status = "adapter_limit"
	default:
		a.bytes += size
		sum := sha256.Sum256(data)
		f.Status = "complete"
		f.SHA256 = hex.EncodeToString(sum[:])
		f.Data = slices.Clone(data)
	}
}

func (a *resolutionInventory) extend(ctx context.Context, root *os.Root, opts Options, report *profile.Report) error {
	if a.codes == nil && len(a.adapters) > 0 {
		a.codes = make(map[string][]string)
	}
	slices.SortFunc(a.adapters, func(x, y *adapterObservation) int { return strings.Compare(x.file.Path, y.file.Path) })
	limit := declarations.MaxManifestBytes
	if opts.MaxFileBytes > 0 {
		limit = min(limit, opts.MaxFileBytes)
	}
	// Only follow explicit requirement/constraint links from selected roots.
	// A queue avoids recursive host reads and naturally terminates cycles.
	var pending map[string]*adapterObservation
	queue := a.adapters[:0]
	for _, o := range a.adapters {
		if o.auxiliary {
			if pending == nil {
				pending = make(map[string]*adapterObservation)
			}
			pending[o.file.Path] = o
		} else {
			queue = append(queue, o)
		}
	}
	files := make([]resolution.AdapterFile, 0, len(queue))
	for i := 0; i < len(queue); i++ {
		o := queue[i]
		if err := ctx.Err(); err != nil {
			return err
		}
		f := &o.file
		if s := o.selected; s != nil {
			switch {
			case s.size < 0 || s.size > limit:
				f.Status = "oversize"
			case s.size > adapterBytes-a.bytes:
				f.Status = "adapter_limit"
			default:
				data, size, err := selectedSourceAvailabilityRead(root, *s)(ctx, limit+1)
				if err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
						return err
					}
					if opts.ErrorPolicy != ErrorPolicyContinue {
						return fmt.Errorf("read resolution input %s: %w", s.path, err)
					}
				}
				a.captureAdapter(f, data, s.size, size, limit+1, err)
			}
		}
		if f.Status == "complete" {
			if text, _ := resolution.RequirementsPath(f.Path); text && len(pending) > 0 {
				for _, target := range resolution.RequirementsLinks(f.Path, f.Data) {
					if next := pending[target]; next != nil {
						queue = append(queue, next)
						delete(pending, target)
					}
				}
			}
			switch path.Base(f.Path) {
			case "setup.py":
				a.codes[f.Path] = []string{"python_setup_script"}
			case "gradle-wrapper.properties":
				a.codes[f.Path] = []string{"gradle_wrapper_properties"}
			case "package.json":
				var manifest struct {
					Scripts map[string]json.RawMessage `json:"scripts"`
				}
				if json.Unmarshal(f.Data, &manifest) == nil {
					for _, k := range []string{"preinstall", "install", "postinstall", "prepublish", "preprepare", "prepare", "postprepare"} {
						var s string
						if json.Unmarshal(manifest.Scripts[k], &s) == nil && strings.TrimSpace(s) != "" {
							a.codes[f.Path] = []string{"npm_lifecycle_script"}
							break
						}
					}
				}
			}
		}
		files = append(files, *f)
	}
	resolution.Extend(report.ResolutionUnits, files, report.Declarations, a.work)
	a.adapters = nil
	return ctx.Err()
}
