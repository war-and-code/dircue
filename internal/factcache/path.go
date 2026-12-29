package factcache

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
)

// CheckSources rejects cache locations inside any newly discovered source,
// including a Git checkout or metadata directory outside the selected path.
func (s *Store) CheckSources(roots ...string) error {
	if s == nil {
		return nil
	}
	for i, root := range roots {
		if slices.Contains(roots[:i], root) {
			continue
		}
		if _, err := ValidateDir(root, s.dir); err != nil {
			return err
		}
	}
	return nil
}

// A parent cache can also write into a source whose name is a cache shard.
// Compare identities of existing ancestors to catch symlinks and aliases on
// case-insensitive volumes without assuming both paths share a volume.
func ValidateDir(root, cache string) (string, error) {
	if cache == "" {
		return "", nil
	}
	r, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	r, err = filepath.EvalSymlinks(r)
	if err != nil {
		return "", err
	}
	c, err := filepath.Abs(cache)
	if err != nil {
		return "", err
	}
	ancestor := c
	var suffix []string
	for {
		resolved, e := filepath.EvalSymlinks(ancestor)
		if e == nil {
			ancestor = resolved
			break
		}
		if !os.IsNotExist(e) {
			return "", e
		}
		next := filepath.Dir(ancestor)
		if next == ancestor {
			return "", e
		}
		suffix = append(suffix, filepath.Base(ancestor))
		ancestor = next
	}
	if err := rejectCacheOverlap(r, ancestor); err != nil {
		return "", err
	}
	if len(suffix) == 0 {
		if err := rejectCacheOverlap(ancestor, r); err != nil {
			return "", err
		}
	}
	for i := len(suffix) - 1; i >= 0; i-- {
		ancestor = filepath.Join(ancestor, suffix[i])
	}
	return ancestor, nil
}

func rejectCacheOverlap(parent, child string) error {
	parentInfo, err := os.Stat(parent)
	if err != nil {
		return err
	}
	for current := child; ; current = filepath.Dir(current) {
		info, err := os.Stat(current)
		if err != nil {
			return err
		}
		if os.SameFile(parentInfo, info) {
			return errors.New("cache directory and selected source must be separate, with neither inside the other")
		}
		if filepath.Dir(current) == current {
			return nil
		}
	}
}
