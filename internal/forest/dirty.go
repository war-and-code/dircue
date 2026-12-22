package forest

import (
	"bytes"
	"encoding/binary"
	"io"
	"io/fs"
	"os"
	"sort"

	"github.com/war-and-code/dircue/v2/third_party/go-git/plumbing"
	"github.com/war-and-code/dircue/v2/third_party/go-git/plumbing/filemode"
	"github.com/war-and-code/dircue/v2/third_party/go-git/plumbing/format/index"
)

type DirtySummary struct {
	Status         string   `json:"status"`
	Reasons        []string `json:"reasons"`
	Modified       int      `json:"modified"`
	Deleted        int      `json:"deleted"`
	Untracked      int      `json:"untracked"`
	ModifiedPaths  []string `json:"modified_paths"`
	DeletedPaths   []string `json:"deleted_paths"`
	UntrackedPaths []string `json:"untracked_paths"`
}

// DirtyWorktree compares bounded raw worktree bytes to the Git index. Index vs
// HEAD, filters and ignore rules are deliberately not modeled, so it is partial.
func DirtyWorktree(root *os.Root, dir string) DirtySummary {
	out := DirtySummary{Status: "partial", Reasons: []string{"staged_changes_and_ignore_rules_uninspected"}, ModifiedPaths: []string{}, DeletedPaths: []string{}, UntrackedPaths: []string{}}
	worktree, e := root.OpenRoot(dir)
	if e != nil {
		out.Reasons = append(out.Reasons, "worktree_unreadable")
		return out
	}
	defer worktree.Close()
	idxPath := ".git/index"
	st, e := worktree.Lstat(idxPath)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 8<<20 {
		out.Reasons = append(out.Reasons, "index_unreadable_or_limit")
		return out
	}
	f, e := openForestFile(worktree, idxPath)
	if e != nil {
		out.Reasons = append(out.Reasons, "index_unreadable_or_limit")
		return out
	}
	opened, statErr := f.Stat()
	if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(st, opened) {
		f.Close()
		out.Reasons = append(out.Reasons, "index_unreadable_or_limit")
		return out
	}
	data, e := io.ReadAll(io.LimitReader(f, (8<<20)+1))
	f.Close()
	if e != nil || len(data) > 8<<20 || int64(len(data)) != st.Size() || len(data) < 12 || binary.BigEndian.Uint32(data[8:12]) > 10000 {
		out.Reasons = append(out.Reasons, "index_unreadable_or_limit")
		return out
	}
	var idx index.Index
	if index.NewDecoder(bytes.NewReader(data)).Decode(&idx) != nil {
		out.Reasons = append(out.Reasons, "index_parse_failed")
		return out
	}
	tracked := map[string]bool{}
	gitlinks := map[string]bool{}
	var modified, deleted, untracked []string
	remaining := int64(64 << 20)
	for _, v := range idx.Entries {
		if v == nil || !memberPath(v.Name) {
			out.Reasons = append(out.Reasons, "index_entry_unsupported")
			continue
		}
		tracked[v.Name] = true
		if v.Mode == filemode.Submodule {
			gitlinks[v.Name] = true
			out.Reasons = append(out.Reasons, "index_entry_unsupported")
			continue
		}
		if v.Stage != 0 || v.SkipWorktree || v.IntentToAdd {
			out.Reasons = append(out.Reasons, "index_entry_unsupported")
			continue
		}
		p := v.Name
		st, e := worktree.Lstat(p)
		if e != nil {
			if os.IsNotExist(e) {
				deleted = append(deleted, v.Name)
			} else {
				out.Reasons = append(out.Reasons, "worktree_unreadable")
			}
			continue
		}
		if !st.Mode().IsRegular() || st.Size() > 8<<20 || st.Size() > remaining {
			out.Reasons = append(out.Reasons, "worktree_content_uninspected")
			continue
		}
		f, e := openForestFile(worktree, p)
		if e != nil {
			out.Reasons = append(out.Reasons, "worktree_unreadable")
			continue
		}
		opened, statErr := f.Stat()
		if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(st, opened) {
			f.Close()
			out.Reasons = append(out.Reasons, "worktree_unreadable")
			continue
		}
		b, e := io.ReadAll(io.LimitReader(f, min(int64(8<<20), remaining)+1))
		f.Close()
		remaining -= int64(len(b))
		if e != nil || int64(len(b)) != st.Size() {
			out.Reasons = append(out.Reasons, "worktree_unreadable")
			continue
		}
		if plumbing.ComputeHash(plumbing.BlobObject, b) != v.Hash {
			modified = append(modified, v.Name)
		}
	}
	visited := 0
	_ = fs.WalkDir(worktree.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		visited++
		if visited > 10000 {
			out.Reasons = append(out.Reasons, "worktree_entry_limit")
			return fs.SkipAll
		}
		if err != nil {
			out.Reasons = append(out.Reasons, "worktree_unreadable")
			return nil
		}
		if p == "." {
			return nil
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == ".hg" || d.Name() == ".svn" || gitlinks[p]) {
			return fs.SkipDir
		}
		if d.Type().IsRegular() {
			rel := p
			if !tracked[rel] {
				untracked = append(untracked, rel)
			}
		}
		return nil
	})
	sort.Strings(modified)
	sort.Strings(deleted)
	sort.Strings(untracked)
	sort.Strings(out.Reasons)
	out.Reasons = compactStrings(out.Reasons)
	out.Modified = len(modified)
	out.Deleted = len(deleted)
	out.Untracked = len(untracked)
	out.ModifiedPaths = append([]string{}, modified[:min(len(modified), 20)]...)
	out.DeletedPaths = append([]string{}, deleted[:min(len(deleted), 20)]...)
	out.UntrackedPaths = append([]string{}, untracked[:min(len(untracked), 20)]...)
	return out
}
func compactStrings(in []string) []string {
	if len(in) == 0 {
		return in
	}
	j := 1
	for i := 1; i < len(in); i++ {
		if in[i] != in[j-1] {
			in[j] = in[i]
			j++
		}
	}
	return in[:j]
}
