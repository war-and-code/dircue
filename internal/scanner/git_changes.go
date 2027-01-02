package scanner

import (
	"errors"
	"slices"

	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/filemode"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/object"
)

const maxRangePathBytes = 32 << 20

// GitChanges compares non-directory entries during two consecutive scans.
// The callbacks see the exact tree used by each resolution inventory, including
// links, mode changes and paths whose contents could not be inspected.
type GitChanges struct {
	entries              map[string]rangeEntry
	baseBytes, headBytes int
}

type rangeEntry struct {
	hash                plumbing.Hash
	mode                filemode.FileMode
	seenHead, unchanged bool
}

func (g *GitChanges) Base(name string, entry object.TreeEntry) error {
	if err := g.reserve(name, &g.baseBytes); err != nil {
		return err
	}
	if _, ok := g.entries[name]; ok {
		return errors.New("duplicate path in Git base tree")
	}
	g.entries[name] = rangeEntry{hash: entry.Hash, mode: entry.Mode}
	return nil
}

func (g *GitChanges) Head(name string, entry object.TreeEntry) error {
	if err := g.reserve(name, &g.headBytes); err != nil {
		return err
	}
	prev, found := g.entries[name]
	if prev.seenHead {
		return errors.New("duplicate path in Git head tree")
	}
	prev.seenHead = true
	prev.unchanged = found && prev.hash == entry.Hash && prev.mode == entry.Mode
	g.entries[name] = prev
	return nil
}

func (g *GitChanges) reserve(name string, used *int) error {
	if len(name) > maxRangePathBytes-*used {
		return errors.New("Git range exceeds 32 MiB of paths on one side")
	}
	if g.entries == nil {
		g.entries = make(map[string]rangeEntry)
	}
	*used += len(name)
	return nil
}

func (g *GitChanges) Changed(name string) bool {
	e, ok := g.entries[name]
	return ok && !e.unchanged
}

func (g *GitChanges) Paths() []string {
	paths := []string{}
	for name, entry := range g.entries {
		if !entry.unchanged {
			paths = append(paths, name)
		}
	}
	slices.Sort(paths)
	return paths
}
