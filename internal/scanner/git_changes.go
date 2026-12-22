package scanner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/third_party/go-git/plumbing"
	"github.com/war-and-code/dircue/v2/third_party/go-git/plumbing/filemode"
)

// ChangedGitPaths compares immutable commit trees, including modes and removed
// entries. It never reads blob contents or consults the working-tree index.
func ChangedGitPaths(ctx context.Context, root, base, head string, limit int) ([]string, error) {
	if !fullSHA1(base) || !fullSHA1(head) || limit < 1 {
		return nil, errors.New("range requires bound commit IDs and a positive path limit")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	type identity struct {
		hash plumbing.Hash
		mode filemode.FileMode
	}
	before := make(map[string]identity)
	changed := []string{}
	walk := func(commit string, first bool) (err error) {
		snap, _, err := openGitSnapshot(ctx, abs, Options{Source: "git", Revision: commit, MaxTreeSize: limit}, false, 1)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, snap.close()) }()
		walker := newGitTreeIterator(snap.storage, snap.tree)
		pathBytes, count := 0, 0
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			name, e, err := walker.Next()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return fmt.Errorf("enumerate range: %w", err)
			}
			if e.Mode == filemode.Dir {
				continue
			}
			count++
			pathBytes += len(name)
			if count > limit || pathBytes > 32<<20 {
				return errors.New("Git range exceeds path inventory limit")
			}
			if !utf8.ValidString(name) {
				return errors.New("Git range path is not valid UTF-8")
			}
			id := identity{e.Hash, e.Mode}
			if first {
				before[name] = id
				continue
			}
			if old, ok := before[name]; !ok || old != id {
				changed = append(changed, name)
			}
			delete(before, name)
		}
	}
	if err := walk(base, true); err != nil {
		return nil, err
	}
	if err := walk(head, false); err != nil {
		return nil, err
	}
	for name := range before {
		changed = append(changed, name)
	}
	slices.Sort(changed)
	return changed, nil
}
