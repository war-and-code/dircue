package forest

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
)

var errEntryLimit = errors.New("forest entry limit")

// fs.WalkDir sorts each directory before invoking the callback. Limit the
// enumeration itself too. Do not retain an arbitrary filesystem-order subset
// when a directory is wider than the remaining budget.
type boundedWalkFS struct {
	fs.FS
	root      *os.Root
	remaining int
}

func (b *boundedWalkFS) Stat(name string) (fs.FileInfo, error) {
	return b.root.Lstat(name)
}

func (b *boundedWalkFS) ReadDir(name string) ([]fs.DirEntry, error) {
	f, err := openForestFile(b.root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(b.remaining + 1)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(entries) > b.remaining {
		return nil, errEntryLimit
	}
	b.remaining -= len(entries)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}

func walkBounded(root *os.Root, dir string, limit int, fn fs.WalkDirFunc) {
	b := &boundedWalkFS{FS: root.FS(), root: root, remaining: min(discoveryEntryCap, limit)}
	_ = fs.WalkDir(b, dir, func(p string, d fs.DirEntry, err error) error {
		result := fn(p, d, err)
		if err == errEntryLimit {
			return fs.SkipAll
		}
		return result
	})
}
