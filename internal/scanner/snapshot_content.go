package scanner

import (
	"context"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/profile"
)

// SnapshotContent consumes the selected jobs of one Scan. The scanner owns
// this accumulator until completion, when Report becomes available.
type SnapshotContent struct {
	Shapes, Artifacts, SuppressNames bool
	Report                           *ContentReport
	files                            []*job
	pathBytes                        int
	invalidPaths                     int64
	overflow                         bool
}

func (s *SnapshotContent) add(j *job) {
	// Like standalone Content, omit worktree pointers and unrepresentable paths.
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
		// Drop the whole population on overflow. Worker arrival order must never
		// determine which files appear to have been selected.
		s.files = nil
		s.overflow = true
		return
	}
	s.files = append(s.files, j)
}

func (s *SnapshotContent) finish(ctx context.Context, root *os.Root, snap *gitSnapshot, opts Options, p *profile.Report, fallback *profile.Warning) error {
	c := newContentCollector(ContentOptions{Top: 10, TreeSize: opts.MaxTreeSize, MaxFileBytes: opts.MaxFileBytes, ErrorPolicy: opts.ErrorPolicy, Shapes: s.Shapes, Artifacts: s.Artifacts, SuppressNames: s.SuppressNames})
	if snap != nil {
		c.report.Source = "git"
		c.report.Tree = snap.tree.Hash.String()
	}
	if fallback != nil {
		c.omit(fallback.Code, 1)
	}
	if s.overflow {
		c.omit("snapshot_inventory_limit", 1)
	}
	c.omit("invalid_path", s.invalidPaths)
	c.omit("summarized_tree", int64(len(p.SummarizedTrees)))
	for _, w := range p.Warnings {
		switch w.Code {
		case "permission_denied", "walk_error":
			c.omit("directory_unreadable", 1)
		case "missing_git_object":
			c.omit("git_object_unreadable", 1)
		case "tree_size_limit", "file_read_error", "nonportable_path":
			c.omit(w.Code, 1)
		}
	}
	roles := map[string]string{}
	for _, j := range s.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if manifestCandidate(j.path) {
			dir := path.Dir(j.path)
			roles[dir] = mergeManifestRole(roles[dir], j.path)
		}
	}
	slices.SortFunc(s.files, func(a, b *job) int { return strings.Compare(a.path, b.path) })
	for _, j := range s.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		role := roles["."]
		for name := j.path; len(roles) > 0; {
			i := strings.LastIndexByte(name, '/')
			if i < 0 {
				break
			}
			name = name[:i]
			if local := roles[name]; local != "" {
				role = local
				break
			}
		}
		if err := c.observe(*j, role, j.executable); err != nil {
			return err
		}
	}
	s.files = nil
	var err error
	s.Report, err = c.finish(ctx, root)
	if err == nil {
		s.Report.Overflow = s.Report.Overflow || s.overflow || s.Report.Omissions["tree_size_limit"] > 0
	}
	return err
}
