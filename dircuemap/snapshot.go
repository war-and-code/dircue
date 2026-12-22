package dircuemap

import (
	"context"
	"errors"
	"time"

	"github.com/war-and-code/dircue/internal/profile"
	"github.com/war-and-code/dircue/internal/scanner"
	"github.com/war-and-code/dircue/internal/structure"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

// SnapshotOptions composes one selected inventory. Source and resolution
// options live in Map. A zero digest scope skips the optional directory walk.
type SnapshotOptions struct {
	Map                                       Options
	Projects, Metrics, Lockfiles, Assessment  bool
	Content, Shapes, Artifacts, SuppressNames bool
	Structure                                 *StructuralOptions
}

// StructuralOptions requires a separately selected, trusted local worker.
type StructuralOptions struct {
	Worker              string
	Functions, Hotspots bool
	MaxFileBytes        int64
	Timeout             time.Duration
}

type Profile = profile.Report
type ContentReport = scanner.ContentReport

// SnapshotReport carries compatible profile and graph sections produced by
// the same scan. Each section retains its own coverage and omission evidence.
type SnapshotReport struct {
	SchemaVersion string          `json:"schema_version"`
	Kind          string          `json:"kind"`
	Map           mapdoc.Document `json:"map"`
	Profile       *Profile        `json:"profile"`
	Content       *ContentReport  `json:"content,omitempty"`
}

type snapshotRequest struct {
	options SnapshotOptions
	report  SnapshotReport
	content *scanner.SnapshotContent
}

func (r *snapshotRequest) configure(o *scanner.Options) error {
	q := r.options
	o.Projects = q.Projects
	o.Lockfiles = q.Lockfiles
	o.Assessment = q.Assessment
	if q.Metrics {
		o.Metrics = &scanner.MetricsOptions{}
	}
	if q.Structure != nil {
		worker, err := structure.New(structure.Options(*q.Structure))
		if err != nil {
			return err
		}
		o.Structure = worker
	}
	if q.SuppressNames && !q.Shapes {
		return errors.New("suppressing field names requires shapes")
	}
	if q.Content || q.Shapes || q.Artifacts {
		r.content = &scanner.SnapshotContent{Shapes: q.Shapes, Artifacts: q.Artifacts, SuppressNames: q.SuppressNames}
		o.Content = r.content
	}
	return nil
}

// Snapshot produces one envelope without rerunning source selection between
// sections. No structural worker is invoked unless explicitly selected.
func Snapshot(ctx context.Context, root string, opts SnapshotOptions) (SnapshotReport, error) {
	if opts.Map.DigestScope == "" {
		opts.Map.DigestScope = "off"
	}
	r := snapshotRequest{options: opts}
	d, err := build(ctx, root, opts.Map, &r)
	if err != nil {
		return SnapshotReport{}, err
	}
	r.report.SchemaVersion = "2.0.0"
	r.report.Kind = "snapshot"
	r.report.Map = d
	r.report.Profile.Root = "."
	if r.content != nil {
		r.report.Content = r.content.Report
	}
	return r.report, nil
}
