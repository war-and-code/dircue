package scanner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/internal/declarations"
	"github.com/war-and-code/dircue/internal/projects"
	"github.com/war-and-code/dircue/internal/resolution"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

// Capture the exact bytes the declaration reader accepts. A second lookup
// could bind a newly edited file to facts from the old one in directory mode.
type resolutionInventory struct {
	adapters             []*adapterObservation
	bytes                int64
	codes                map[string][]string
	observations         []*resolution.InputObservation
	incomplete, overflow bool
}

func (a *resolutionInventory) observe(v result) {
	if v.unreadableTree || v.envTree != nil {
		a.incomplete = true
	}
	for _, w := range v.warnings {
		if w.Code == "tree_size_limit" {
			a.incomplete = true
		}
	}
	if a.codes == nil {
		a.codes = make(map[string][]string)
	}
	if v.selectedJob != nil && resolution.Marker(v.path) {
		if len(a.codes) < declarations.MaxDocuments {
			a.codes[v.path] = nil
		} else {
			a.incomplete = true
			a.overflow = true
		}
	}
	a.observeAdapter(v)
	if !resolution.IsInput(v.path) {
		return
	}
	// Once the retention bound is crossed, discard the whole selection rather
	// than letting worker scheduling decide which manifests survive.
	if len(a.observations) >= declarations.MaxDocuments {
		a.incomplete = true
		a.overflow = true
		return
	}
	o := &resolution.InputObservation{Path: v.path, Status: "nonregular"}
	a.observations = append(a.observations, o)
	c := v.declarationFile
	if c == nil || c.Read == nil {
		if v.omission == "file_read_error" {
			o.Status = "unreadable"
		}
		return
	}
	o.Status = "uninspected"
	if c.Size > declarations.MaxManifestBytes {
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
		case size != c.Size || int64(len(data)) != size:
			o.Status = "changed"
		default:
			a.codes[v.path] = projects.MavenConditions(data)
			hash := sha256.Sum256(data)
			o.SHA256 = hex.EncodeToString(hash[:])
			o.Status = "complete"
		}
		return data, size, err
	}
}
func (a *resolutionInventory) finish(r *declarations.Report) *mapdoc.ResolutionReport {
	if a.overflow {
		return resolution.Build(nil, nil, false)
	}
	observations := make([]resolution.InputObservation, 0, len(a.observations))
	for _, o := range a.observations {
		observations = append(observations, *o)
	}
	slices.SortFunc(observations, func(x, y resolution.InputObservation) int { return strings.Compare(x.Path, y.Path) })
	return resolution.Build(r, observations, !a.incomplete)
}
