package scanner

import (
	"context"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/targets"
)

// SnapshotTargets observes the same selected source as Scan, with independent bounds.
type SnapshotTargets struct {
	Limits       targets.Limits
	Report       *targets.Report
	files        []*job
	pathBytes    int
	overflow     bool
	kinds        map[string]string
	invalidPaths int64
	excluded     int64
}

func (s *SnapshotTargets) add(j *job, kind string) {
	if path.Base(j.path) == ".git" {
		return
	}
	if !utf8.ValidString(j.path) {
		s.invalidPaths++
		return
	}
	if s.overflow {
		return
	}
	s.pathBytes += len(j.path)
	if len(s.files) >= DefaultMaxTreeSize || s.pathBytes > 32<<20 {
		s.files = nil
		s.overflow = true
		return
	}
	s.files = append(s.files, j)
	if kind != "" {
		if s.kinds == nil {
			s.kinds = map[string]string{}
		}
		s.kinds[j.path] = kind
	}
}
func (s *SnapshotTargets) finish(ctx context.Context, root *os.Root, opts Options, p *profile.Report, fallback *profile.Warning) error {
	s.Report = targets.New(s.Limits)
	s.Report.Omit("invalid_path", s.invalidPaths)
	s.Report.Omit("non_regular_or_unreadable", s.excluded)
	if s.overflow {
		s.Report.Omit("snapshot_inventory_limit", 1)
	}
	if fallback != nil {
		s.Report.Omit(fallback.Code, 1)
	}
	s.Report.Omit("summarized_tree", int64(len(p.SummarizedTrees)))
	for _, w := range p.Warnings {
		switch w.Code {
		case "permission_denied", "walk_error", "missing_git_object", "tree_size_limit", "file_read_error", "invalid_path", "nonportable_path":
			s.Report.Omit(w.Code, 1)
		}
	}
	slices.SortFunc(s.files, func(a, b *job) int { return strings.Compare(a.path, b.path) })
	layouts := map[string]bool{}
	for _, j := range s.files {
		if path.Base(j.path) == "oci-layout" {
			layouts[j.path] = true
		}
	}
	unassigned := map[string]bool{}
	if p.ResolutionUnits != nil {
		for _, u := range p.ResolutionUnits.Unassigned {
			unassigned[u.Path] = true
		}
	}
	for _, j := range s.files {
		if opts.MaxFileBytes > 0 && j.size > opts.MaxFileBytes {
			s.Report.Omit("file_too_large", 1)
		}
		kind := targets.Kind(j.path, j.executable)
		if marker, ok := targets.OCIMarker(j.path); ok && layouts[marker] {
			kind = "oci_component"
		}
		if signature := s.kinds[j.path]; kind == "" || kind == "executable" && signature == "archive" {
			kind = signature
		}
		if unassigned[j.path] {
			kind = "manifest"
		}
		if kind == "" {
			continue
		}
		var err error
		candidate := *formatCandidate(root, *j)
		if opts.MaxFileBytes > 0 && j.size > opts.MaxFileBytes {
			err = s.Report.ObserveSkipped(ctx, candidate, kind, "file_too_large")
		} else {
			err = s.Report.Observe(ctx, candidate, kind)
		}
		if err != nil {
			return err
		}
	}
	s.files = nil
	s.kinds = nil
	s.Report.Finish()
	return nil
}
