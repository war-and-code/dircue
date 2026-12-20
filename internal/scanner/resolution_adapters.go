package scanner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/internal/declarations"
	"github.com/war-and-code/dircue/internal/profile"
	"github.com/war-and-code/dircue/internal/resolution"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

const adapterBytes = 16 << 20

type adapterObservation struct {
	file     resolution.AdapterFile
	selected *job
}

func (a *resolutionInventory) observeAdapter(v result) {
	if !resolution.IsAdapterInput(v.path) && !resolution.IsGradleInput(v.path) {
		return
	}
	if strings.Contains("/"+v.path+"/", "/node_modules/") {
		return
	}
	if len(a.adapters) >= declarations.MaxDocuments {
		a.overflow = true
		a.incomplete = true
		return
	}
	o := &adapterObservation{file: resolution.AdapterFile{Path: v.path, Status: "nonregular"}, selected: v.selectedJob}
	a.adapters = append(a.adapters, o)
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
			a.captureAdapter(&o.file, data, c.Size, size, limit, err)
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
	if a.overflow {
		a.adapters = nil
	}
	slices.SortFunc(a.adapters, func(x, y *adapterObservation) int { return strings.Compare(x.file.Path, y.file.Path) })
	limit := declarations.MaxManifestBytes
	if opts.MaxFileBytes > 0 {
		limit = min(limit, opts.MaxFileBytes)
	}
	files := make([]resolution.AdapterFile, 0, len(a.adapters))
	for _, o := range a.adapters {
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
					if opts.ErrorPolicy != ErrorPolicyContinue {
						return fmt.Errorf("read resolution input %s: %w", s.path, err)
					}
				}
				a.captureAdapter(f, data, s.size, size, limit+1, err)
			}
		}
		if f.Status == "complete" {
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
	r := report.ResolutionUnits
	g, gu := resolution.Gradle(files)
	other, ou := resolution.Adapters(files, report.Declarations)
	r.Units = append(append(r.Units, g...), other...)
	r.Unassigned = append(append(r.Unassigned, gu...), ou...)
	slices.SortFunc(r.Units, func(x, y mapdoc.ResolutionUnit) int { return strings.Compare(x.ID, y.ID) })
	slices.SortFunc(r.Unassigned, func(x, y mapdoc.ResolutionUnassigned) int { return strings.Compare(x.Path, y.Path) })
	for i := range r.Units {
		u := &r.Units[i]
		if u.Ecosystem == "maven" {
			u.AdapterVersion = "maven-local-inputs-v1"
		}
		if !r.InventoryComplete {
			u.Coverage.LocalMembership = "partial"
			u.Coverage.LocalInputs = "partial"
			u.Fingerprint.Status = "partial"
			u.Fingerprint.Digest = ""
		}
	}
	a.adapters = nil
	return ctx.Err()
}
