package scanner

import (
	"container/heap"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/resolution"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
)

// Each family has an independent selection heap and retention allowance.
// JavaScript managers share one because their competing claims overlap.
type adapterPool struct {
	adapters               adapterHeap
	text                   textHeap
	bytes, lockBytes       int64
	heapReady, legacyLimit bool
}

type adapterObservation struct {
	file            resolution.AdapterFile
	selected        *job
	evicted, legacy bool
}

type adapterHeap []*adapterObservation

func (h adapterHeap) Len() int           { return len(h) }
func (h adapterHeap) Less(i, j int) bool { return h[i].file.Path > h[j].file.Path }
func (h adapterHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *adapterHeap) Push(x any)        { *h = append(*h, x.(*adapterObservation)) }
func (h *adapterHeap) Pop() any          { v := (*h)[len(*h)-1]; *h = (*h)[:len(*h)-1]; return v }

// Retain deferred jobs for Python includes, Gradle catalogs and migrations.
// Allocate observations only for inputs reached from selected manifests.
type textHeap []*job

func (h textHeap) Len() int           { return len(h) }
func (h textHeap) Less(i, j int) bool { return h[i].path > h[j].path }
func (h textHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *textHeap) Push(x any)        { *h = append(*h, x.(*job)) }
func (h *textHeap) Pop() any          { v := (*h)[len(*h)-1]; *h = (*h)[:len(*h)-1]; return v }

func (a *resolutionInventory) limitAdapter(group, name string) {
	if a.adapterLimits.Omitted == nil {
		a.adapterLimits.Omitted = make(map[string]string)
	}
	if previous, ok := a.adapterLimits.Omitted[group]; !ok || name < previous {
		a.adapterLimits.Omitted[group] = name
	}
}

func (a *resolutionInventory) omitAdapter(group, name string) {
	a.limitAdapter(group, name)
	if resolution.AdapterManifest(name) || resolution.IsAdapterLock(name) || strings.HasSuffix(name, ".versions.toml") {
		a.adapterOmitted++
	}
}

func (a *resolutionInventory) observeAdapter(v result) {
	if strings.Contains(v.path, "node_modules") && declarations.InstalledNPM(v.path) {
		return
	}
	if !a.buildSrcLimit && strings.Contains(v.path, "buildSrc/") {
		// Infer directory presence from selected paths, including Git trees
		// containing only source files and no buildSrc manifest.
		for dir := path.Dir(v.path); dir != "." && dir != "/"; dir = path.Dir(dir) {
			if path.Base(dir) != "buildSrc" || !resolution.ValidPath(dir) {
				continue
			}
			if a.buildSrc == nil {
				a.buildSrc = map[string]bool{}
			}
			if len(a.buildSrc) >= a.adapterLimits.Normalized().MaxFiles && !a.buildSrc[dir] {
				// An arbitrary prefix depends on worker completion order.
				a.buildSrc = nil
				a.buildSrcLimit = true
				a.omitAdapter("gradle", "buildSrc")
				break
			}
			a.buildSrc[dir] = true
		}
	}
	group := resolution.AdapterGroup(v.path)
	if group == "" {
		if !resolution.IsGradleInput(v.path) {
			return
		}
		group = "gradle"
	}
	if !resolution.ValidPath(v.path) {
		if group == "migration" && resolution.MigrationInputKind(v.path) != "" {
			a.omitMigration(v.path)
			return
		}
		a.omitAdapter(group, v.path)
		return
	}
	if a.pools == nil {
		a.pools = make(map[string]*adapterPool)
		a.adapterLimits = a.adapterLimits.Normalized()
	}
	p := a.pools[group]
	if p == nil {
		p = &adapterPool{}
		a.pools[group] = p
	}
	if group == "python" || group == "gradle" || group == "migration" {
		text, root := resolutionrules.RequirementsPath(v.path)
		if group == "migration" {
			text, root = resolution.MigrationInputKind(v.path) != "", false
		}
		if group == "gradle" {
			text = strings.HasSuffix(v.path, ".toml") && !strings.HasSuffix(v.path, ".versions.toml")
			root = false
		}
		a.hasRequirementsRoot = a.hasRequirementsRoot || root
		// conanfile.txt is independently observable, even when no Python
		// requirements file references it.
		if text && !root && !(group == "python" && resolution.AdapterManifest(v.path)) {
			j := v.selectedJob
			if j == nil || v.omission == "file_read_error" || v.omission == "missing_git_object" {
				j = &job{path: v.path, size: -1}
			}
			limit := a.adapterLimits.MaxFiles
			if len(p.text) < limit {
				p.text = append(p.text, j)
				if len(p.text) == limit {
					heap.Init(&p.text)
				}
			} else {
				if j.path < p.text[0].path {
					p.text[0], j = j, p.text[0]
					heap.Fix(&p.text, 0)
				}
				if group == "python" {
					a.omitText(j.path)
				} else if group == "migration" {
					a.omitMigration(j.path)
				}
			}
			return
		}
	}
	o := &adapterObservation{file: resolution.AdapterFile{Path: v.path, Status: "nonregular"}, selected: v.selectedJob}
	// Legacy reads arrive in worker order. Qualify all of them on byte
	// overflow, including any files displaced from the final lexical prefix.
	if c := v.declarationFile; c != nil && c.Legacy != nil {
		o.legacy = true
		o.selected = nil
		if !p.legacyLimit && int64(len(v.legacyAdapter)) > a.adapterLimits.MaxBytes-p.bytes {
			p.legacyLimit = true
			p.bytes = 0
			for _, prev := range p.adapters {
				if prev.legacy {
					prev.file = resolution.AdapterFile{Path: prev.file.Path, Status: "adapter_limit"}
				}
			}
		}
		if p.legacyLimit {
			o.file.Status = "adapter_limit"
		} else {
			p.capture(&o.file, v.legacyAdapter, c.Size, int64(len(v.legacyAdapter)), declarations.MaxManifestBytes+1, nil, a.adapterLimits)
		}
	}
	if len(p.adapters) < a.adapterLimits.MaxFiles {
		p.adapters = append(p.adapters, o)
	} else {
		if !p.heapReady {
			heap.Init(&p.adapters)
			p.heapReady = true
		}
		dropped := o
		if p.adapters[0].file.Path > v.path {
			dropped = p.adapters[0]
			p.adapters[0] = o
			heap.Fix(&p.adapters, 0)
		}
		a.omitAdapter(group, dropped.file.Path)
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
	// A declaration outside the collector's lexical prefix was never read.
	// Keep the selected job until the callback actually runs. A failed or
	// changed read is final and must never be retried against newer bytes.
	if c := v.declarationFile; v.declarationSelected && c != nil && c.Read != nil {
		read := c.Read
		c.Read = func(ctx context.Context, limit int64) ([]byte, int64, error) {
			o.selected = nil
			data, size, err := read(ctx, limit)
			if !o.evicted {
				p.capture(&o.file, data, c.Size, size, limit, err, a.adapterLimits)
			}
			return data, size, err
		}
	}
}

func (a *resolutionInventory) omitText(name string) {
	if first := a.adapterLimits.FirstOmittedText; first == "" || name < first {
		a.adapterLimits.FirstOmittedText = name
	}
}

// Keep a bounded index of discarded candidate directories by ecosystem.
// Overflow is represented conservatively without depending on arrival order.
func (a *resolutionInventory) omitMigration(name string) {
	kind := resolution.MigrationInputKind(name)
	if kind == "" {
		return
	}
	if a.adapterLimits.MigrationOmitted == nil {
		a.adapterLimits.MigrationOmitted = make(map[string]map[string]bool)
	}
	dirs := a.adapterLimits.MigrationOmitted[kind]
	if dirs == nil {
		dirs = make(map[string]bool)
		a.adapterLimits.MigrationOmitted[kind] = dirs
	}
	if dirs[""] {
		return
	}
	dir := path.Dir(name)
	if !resolution.ValidPath(name) || !dirs[dir] && len(dirs) >= a.adapterLimits.MaxFiles {
		// The empty key cannot be a selected directory. It denotes unknown scope.
		clear(dirs)
		dirs[""] = true
		return
	}
	dirs[dir] = true
}

func migrationUnder(roots map[string]bool, name string) bool {
	if roots["."] {
		return true
	}
	for len(roots) > 0 {
		i := strings.LastIndexByte(name, '/')
		if i < 0 {
			break
		}
		name = name[:i]
		if roots[name] {
			return true
		}
	}
	return false
}

func (p *adapterPool) fits(name string, size int64, limits resolution.AdapterLimits) bool {
	if resolution.IsAdapterLock(name) {
		// Lock syntax and digests survive only as compact facts. Bound total
		// bytes inspected separately from retained manifest buffers.
		return size <= max(limits.LockfileBytes, 4*limits.MaxBytes)-p.lockBytes
	}
	return size <= limits.MaxBytes-p.bytes
}

func (p *adapterPool) capture(f *resolution.AdapterFile, data []byte, expected, size, limit int64, err error, limits resolution.AdapterLimits) {
	switch {
	case err != nil:
		f.Status = "unreadable"
	case size > limit || size == limit && size != expected:
		f.Status = "oversize"
	case size != expected || size != int64(len(data)):
		f.Status = "changed"
	case !p.fits(f.Path, size, limits):
		f.Status = "adapter_limit"
	case resolution.IsAdapterLock(f.Path):
		p.lockBytes += size
		*f = resolution.ObserveLock(f.Path, data)
	default:
		p.bytes += size
		sum := sha256.Sum256(data)
		f.Status = "complete"
		f.SHA256 = hex.EncodeToString(sum[:])
		f.Data = slices.Clone(data)
	}
}

func (p *adapterPool) readSelected(ctx context.Context, root *os.Root, s *job, f *resolution.AdapterFile, limit int64, limits resolution.AdapterLimits) error {
	if s.read == nil && resolution.IsAdapterLock(f.Path) {
		file, size, err := openSelectedRegular(root, f.Path)
		if err != nil {
			f.Status = "unreadable"
			return err
		}
		defer file.Close()
		if size != s.size {
			f.Status = "changed"
			return nil
		}
		*f, err = resolution.ReadLock(f.Path, file, size)
		if f.Status == "complete" {
			p.lockBytes += size
		}
		return err
	}
	data, size, err := selectedSourceAvailabilityRead(root, *s)(ctx, limit+1)
	p.capture(f, data, s.size, size, limit+1, err, limits)
	return err
}

func (a *resolutionInventory) extend(ctx context.Context, root *os.Root, opts Options, report *profile.Report) error {
	if a.codes == nil && len(a.pools) > 0 {
		a.codes = make(map[string][]string)
	}
	var files []resolution.AdapterFile
	for dir := range a.buildSrc {
		files = append(files, resolution.AdapterFile{Path: dir, Status: "directory"})
	}
	for _, group := range slices.Sorted(maps.Keys(a.pools)) {
		p := a.pools[group]
		slices.SortFunc(p.adapters, func(x, y *adapterObservation) int { return strings.Compare(x.file.Path, y.file.Path) })
		queue := p.adapters
		if group == "migration" && len(p.adapters) > 0 && len(p.text) > 0 {
			roots := map[string]map[string]bool{}
			for _, anchor := range p.adapters {
				kind := resolution.MigrationAnchorKind(anchor.file.Path)
				if roots[kind] == nil {
					roots[kind] = map[string]bool{}
				}
				roots[kind][path.Dir(anchor.file.Path)] = true
			}
			slices.SortFunc(p.text, func(x, y *job) int { return strings.Compare(x.path, y.path) })
			for _, candidate := range p.text {
				kind := resolution.MigrationInputKind(candidate.path)
				if !migrationUnder(roots[kind], candidate.path) {
					continue
				}
				if len(queue) >= a.adapterLimits.MaxFiles {
					a.omitMigration(candidate.path)
					continue
				}
				queue = append(queue, &adapterObservation{file: resolution.AdapterFile{Path: candidate.path}, selected: candidate})
			}
		}
		var pending map[string]*job
		if (group == "gradle" || group == "python" && a.hasRequirementsRoot) && len(p.text) > 0 {
			remaining := a.adapterLimits.MaxFiles - len(queue)
			// A full text pool is already a heap. A shorter one can still
			// overflow once primary manifests take their slots.
			if len(p.text) > remaining && len(p.text) < a.adapterLimits.MaxFiles {
				heap.Init(&p.text)
			}
			for len(p.text) > remaining {
				dropped := heap.Pop(&p.text).(*job).path
				if group == "python" {
					a.omitText(dropped)
				}
			}
			pending = make(map[string]*job, len(p.text))
			for _, j := range p.text {
				pending[j.path] = j
			}
		}
		for i := 0; i < len(queue); i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			o := queue[i]
			f := &o.file
			if s := o.selected; s != nil {
				limit := declarations.MaxManifestBytes
				if resolution.IsAdapterLock(f.Path) {
					limit = a.adapterLimits.LockfileBytes
				}
				if opts.MaxFileBytes > 0 {
					limit = min(limit, opts.MaxFileBytes)
				}
				switch {
				case s.size < 0:
					f.Status = "unreadable"
				case s.size > limit:
					f.Status = "oversize"
				case !p.fits(s.path, s.size, a.adapterLimits):
					f.Status = "adapter_limit"
				default:
					if err := p.readSelected(ctx, root, s, f, limit, a.adapterLimits); err != nil {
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
				}
			}
			if f.Status == "adapter_limit" {
				if group == "migration" && resolution.MigrationInputKind(f.Path) != "" {
					a.omitMigration(f.Path)
				} else {
					a.limitAdapter(group, f.Path)
				}
			}
			if f.Status == "complete" {
				if len(pending) > 0 {
					enqueue := func(target string) {
						if next := pending[target]; next != nil {
							queue = append(queue, &adapterObservation{file: resolution.AdapterFile{Path: target}, selected: next})
							delete(pending, target)
						}
					}
					if group == "gradle" {
						for _, target := range resolution.GradleCatalogPaths(f.Path, f.Data) {
							enqueue(target)
						}
					} else if text, _ := resolutionrules.RequirementsPath(f.Path); text {
						for _, target := range resolution.RequirementsLinks(f.Path, f.Data) {
							enqueue(target)
						}
					}
				}
				switch path.Base(f.Path) {
				case "setup.py":
					a.codes[f.Path] = []string{"python_setup_script"}
				case "gradle-wrapper.properties":
					a.codes[f.Path] = []string{"gradle_wrapper_properties"}
				}
			}
			if opts.ManifestFacts != nil && !resolution.IsAdapterLock(f.Path) {
				opts.ManifestFacts.Observe(f.Path, f.Status, f.Data)
			}
			files = append(files, *f)
		}
	}
	a.adapterLimits.Work = a.work
	a.adapterLimits.SourceIncomplete = a.incomplete
	report.ResolutionUnits.OmittedManifests += a.adapterOmitted
	resolution.Extend(report.ResolutionUnits, files, a.pythonFacts, a.adapterLimits)
	opts.NamespaceRules.ApplyFiles(report.ResolutionUnits, report.Declarations, files)
	a.pools = nil
	return ctx.Err()
}
