package dircuemap

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidateCacheDir resolves a cache path and rejects locations within the selected source.
func ValidateCacheDir(root, cache string) (string, error) { return safeCacheDir(root, cache) }

// Cache writes cannot be placed in the selected directory: doing so changes
// later directory scans. Resolve existing ancestors to catch symlink aliases.
func safeCacheDir(root, cache string) (string, error) {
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
	rootInfo, err := os.Stat(r)
	if err != nil {
		return "", err
	}
	for current := ancestor; ; current = filepath.Dir(current) {
		if info, e := os.Stat(current); e == nil && os.SameFile(rootInfo, info) {
			return "", fmt.Errorf("cache directory must be outside the selected source")
		}
		if filepath.Dir(current) == current {
			break
		}
	}
	for i := len(suffix) - 1; i >= 0; i-- {
		ancestor = filepath.Join(ancestor, suffix[i])
	}
	c = filepath.Clean(ancestor)
	rel, err := filepath.Rel(r, c)
	if err != nil {
		return "", err
	}
	if rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("cache directory must be outside the selected source")
	}
	return c, nil
}
