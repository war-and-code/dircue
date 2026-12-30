package forest

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/filemode"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/format/gitignore"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/format/index"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/object"
)

const dirtyEntryLimit = 10_000

type DirtySummary struct {
	Status         string         `json:"status"`
	Reasons        []string       `json:"reasons"`
	Modified       int            `json:"modified"`
	Deleted        int            `json:"deleted"`
	Untracked      int            `json:"untracked"`
	ModifiedPaths  []string       `json:"modified_paths"`
	DeletedPaths   []string       `json:"deleted_paths"`
	UntrackedPaths []string       `json:"untracked_paths"`
	Staged         *StagedChanges `json:"staged,omitempty"`
}

// StagedChanges compares the index to the exact tree used by the root map.
// A rename is represented by an addition and a deletion.
type StagedChanges struct {
	Added         int      `json:"added"`
	Modified      int      `json:"modified"`
	Deleted       int      `json:"deleted"`
	AddedPaths    []string `json:"added_paths"`
	ModifiedPaths []string `json:"modified_paths"`
	DeletedPaths  []string `json:"deleted_paths"`
}

// HeadEntries receives the scanner's existing Git traversal. Reject partial
// sets so a truncated input cannot turn unseen files into apparent additions.
type HeadEntries struct {
	files      map[string]object.TreeEntry
	incomplete bool
}

func (h *HeadEntries) Add(name string, entry object.TreeEntry) error {
	if h.incomplete {
		return nil
	}
	if h.files == nil {
		h.files = make(map[string]object.TreeEntry)
	}
	if _, duplicate := h.files[name]; duplicate || len(h.files) >= dirtyEntryLimit || !memberPath(name) {
		h.incomplete = true
		h.files = nil
		return nil
	}
	h.files[name] = entry
	return nil
}

func samples(names []string) []string {
	slices.Sort(names)
	return append([]string{}, names[:min(len(names), 20)]...)
}

func (h *HeadEntries) compare(tracked map[string]*index.Entry) *StagedChanges {
	if h == nil || h.incomplete {
		return nil
	}
	var added, modified, deleted []string
	for p, entry := range tracked {
		old, found := h.files[p]
		if !found {
			added = append(added, p)
		} else if entry.Hash != old.Hash || entry.Mode != old.Mode {
			modified = append(modified, p)
		}
	}
	for p := range h.files {
		if _, found := tracked[p]; !found {
			deleted = append(deleted, p)
		}
	}
	return &StagedChanges{Added: len(added), Modified: len(modified), Deleted: len(deleted),
		AddedPaths: samples(added), ModifiedPaths: samples(modified), DeletedPaths: samples(deleted)}
}

type DirtyOptions struct {
	Head         *HeadEntries
	Excluded     map[string]bool
	MaxFiles     int
	MaxFileBytes int64
}

// DirtyWorktree reports raw regular file changes separately from changes
// staged in the index. Clean filters and global ignore rules are unknown.
func DirtyWorktree(ctx context.Context, root *os.Root, dir string, opts DirtyOptions) DirtySummary {
	out := DirtySummary{Status: "partial", Reasons: []string{"ignore_rules_approximate", "filters_and_modes_uninspected"}, ModifiedPaths: []string{}, DeletedPaths: []string{}, UntrackedPaths: []string{}}
	worktree, err := root.OpenRoot(dir)
	if err != nil {
		out.Reasons = append(out.Reasons, "worktree_unreadable")
		return out
	}
	defer worktree.Close()
	maxFiles := dirtyEntryLimit
	if opts.MaxFiles > 0 {
		maxFiles = min(maxFiles, opts.MaxFiles)
	}
	maxBytes := int64(8 << 20)
	if opts.MaxFileBytes > 0 {
		maxBytes = min(maxBytes, opts.MaxFileBytes)
	}
	gitDir, ok := metadata(root).GitDir(dir)
	if !ok {
		out.Reasons = append(out.Reasons, "index_unreadable_or_limit")
		return out
	}
	common, ok := metadata(root).CommonDir(gitDir, false)
	if !ok {
		out.Reasons = append(out.Reasons, "commondir_invalid")
		return out
	}
	data, err := readSmallFile(root, path.Join(gitDir, "index"), 8<<20)
	if err != nil {
		out.Reasons = append(out.Reasons, "index_unreadable_or_limit")
		return out
	}
	// Version 4 prefix-compresses names. Its decoded size is not bounded by
	// the input byte cap, so decline it before invoking the index decoder.
	if len(data) < 12 || binary.BigEndian.Uint32(data[4:8]) > 3 {
		out.Reasons = append(out.Reasons, "index_parse_failed")
		return out
	}
	if binary.BigEndian.Uint32(data[8:12]) > uint32(maxFiles) {
		out.Reasons = append(out.Reasons, "index_unreadable_or_limit")
		return out
	}
	var idx index.Index
	if index.NewDecoder(bytes.NewReader(data)).Decode(&idx) != nil {
		out.Reasons = append(out.Reasons, "index_parse_failed")
		return out
	}
	tracked := make(map[string]*index.Entry, len(idx.Entries))
	var modified, deleted, untracked []string
	remaining := int64(64 << 20)
	head := opts.Head
	buf := make([]byte, 32<<10)
	for _, v := range idx.Entries {
		if ctx.Err() != nil {
			out.Reasons = append(out.Reasons, "worktree_cancelled")
			return out
		}
		p := v.Name
		if !memberPath(p) || strings.Count(p, "/") >= 128 || p == ".git" || strings.HasPrefix(p, ".git/") {
			head = nil
			out.Reasons = append(out.Reasons, "index_entry_unsupported")
			continue
		}
		_, duplicate := tracked[p]
		tracked[p] = v
		if v.Stage != 0 || v.IntentToAdd || duplicate {
			head = nil
			out.Reasons = append(out.Reasons, "index_entry_unsupported")
			continue
		}
		if v.SkipWorktree || v.Mode != filemode.Regular && v.Mode != filemode.Executable && v.Mode != filemode.Deprecated {
			out.Reasons = append(out.Reasons, "index_entry_unsupported")
			continue
		}
		if reason := skipTrackedPath(worktree, opts.Excluded, dir, p); reason != "" {
			out.Reasons = append(out.Reasons, reason)
			continue
		}
		st, e := worktree.Lstat(p)
		if e != nil {
			if os.IsNotExist(e) {
				deleted = append(deleted, p)
			} else {
				out.Reasons = append(out.Reasons, "worktree_unreadable")
			}
			continue
		}
		if !st.Mode().IsRegular() || st.Size() < 0 || st.Size() > min(maxBytes, remaining) {
			out.Reasons = append(out.Reasons, "worktree_content_uninspected")
			continue
		}
		remaining -= st.Size()
		hash, err := worktreeHash(worktree, p, st, buf)
		if err != nil {
			out.Reasons = append(out.Reasons, "worktree_unreadable")
			continue
		}
		if hash != v.Hash {
			modified = append(modified, p)
		}
	}
	out.Staged = head.compare(tracked)
	if out.Staged == nil {
		out.Reasons = append(out.Reasons, "staged_changes_uninspected")
	}

	var rules ignoreRules
	rules.load(root, path.Join(common, "info/exclude"), nil)
	walkBounded(worktree, ".", maxFiles, func(p string, d fs.DirEntry, err error) error {
		switch {
		case ctx.Err() != nil:
			out.Reasons = append(out.Reasons, "worktree_cancelled")
			return fs.SkipAll
		case err == errEntryLimit:
			out.Reasons = append(out.Reasons, "worktree_entry_limit")
			return fs.SkipAll
		case err != nil:
			out.Reasons = append(out.Reasons, "worktree_unreadable")
			return nil
		}
		if p == "." {
			rules.load(worktree, ".gitignore", nil)
			return nil
		}
		if d.Name() == ".git" || d.Name() == ".hg" || d.Name() == ".svn" || opts.Excluded[path.Join(dir, p)] {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry := tracked[p]; entry != nil && entry.Mode == filemode.Submodule && d.IsDir() {
			return fs.SkipDir
		}
		parts := strings.Split(p, "/")
		if !memberPath(p) || len(parts) > 128 {
			out.Reasons = append(out.Reasons, "worktree_name_unsupported")
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if rules.ignored(parts, d.IsDir()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			rules.load(worktree, path.Join(p, ".gitignore"), parts)
		} else if d.Type().IsRegular() && tracked[p] == nil {
			untracked = append(untracked, p)
		}
		return nil
	})
	if rules.incomplete {
		out.Reasons = append(out.Reasons, "ignore_rules_incomplete")
	}
	slices.Sort(out.Reasons)
	out.Reasons = slices.Compact(out.Reasons)
	out.Modified = len(modified)
	out.Deleted = len(deleted)
	out.Untracked = len(untracked)
	out.ModifiedPaths = samples(modified)
	out.DeletedPaths = samples(deleted)
	out.UntrackedPaths = samples(untracked)
	return out
}

func skipTrackedPath(worktree *os.Root, excluded map[string]bool, dir, p string) string {
	for parent := p; parent != "."; parent = path.Dir(parent) {
		name := path.Base(parent)
		if excluded[path.Join(dir, parent)] || strings.EqualFold(name, ".git") || name == ".hg" || name == ".svn" {
			return "worktree_content_excluded"
		}
	}
	// A tracked parent directory may have been replaced by a symlink to a
	// different subtree, even one inside this root. Never attribute that data.
	for i := range p {
		if p[i] != '/' {
			continue
		}
		info, err := worktree.Lstat(p[:i])
		if os.IsNotExist(err) {
			return ""
		}
		if err != nil || !info.IsDir() {
			return "worktree_unreadable"
		}
	}
	return ""
}

func worktreeHash(root *os.Root, p string, st fs.FileInfo, buf []byte) (plumbing.Hash, error) {
	f, err := openForestFile(root, p)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(st, actual) || actual.Size() != st.Size() {
		return plumbing.ZeroHash, fs.ErrInvalid
	}
	h := plumbing.NewHasher(plumbing.BlobObject, st.Size())
	n, err := io.CopyBuffer(h, io.LimitReader(f, st.Size()+1), buf)
	if err != nil || n != st.Size() {
		return plumbing.ZeroHash, fs.ErrInvalid
	}
	return h.Sum(), nil
}

// Domains keep rules in sibling directories disjoint. Both pattern count and
// total input are capped to bound matching work across the walk.
type ignoreRules struct {
	patterns   []gitignore.Pattern
	bytes      int
	incomplete bool
}

func (r *ignoreRules) load(root *os.Root, p string, domain []string) {
	if r.bytes >= 128<<10 || len(r.patterns) == 256 {
		r.incomplete = true
		return
	}
	data, err := readSmallFile(root, p, int64(128<<10-r.bytes))
	if err != nil {
		if !os.IsNotExist(err) {
			r.incomplete = true
		}
		return
	}
	r.bytes += len(data)
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if len(r.patterns) == 256 || len(line) > 1024 {
			r.incomplete = true
			return
		}
		r.patterns = append(r.patterns, gitignore.ParsePattern(line, domain))
	}
}

func (r *ignoreRules) ignored(parts []string, dir bool) bool {
	return len(r.patterns) > 0 && gitignore.NewMatcher(r.patterns).Match(parts, dir)
}
