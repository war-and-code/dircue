package scanner

import (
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
	observations         []*resolution.InputObservation
	incomplete, overflow bool
}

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
	// Once the retention bound is crossed, discard the whole selection rather
	// than letting worker scheduling decide which manifests survive.
	if len(a.observations) >= declarations.MaxDocuments {
		a.incomplete = true
		a.overflow = true
		return
	}
	if v.legacyInput != nil {
		a.observations = append(a.observations, v.legacyInput)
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
	if a.overflow {
		return resolution.Build(nil, nil, false)
	}
	observations := make([]resolution.InputObservation, 0, len(a.observations))
	for _, o := range a.observations {
		observations = append(observations, *o)
	}
	return resolution.Build(r, observations, !a.incomplete)
}
