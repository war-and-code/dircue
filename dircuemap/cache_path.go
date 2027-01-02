package dircuemap

import "github.com/war-and-code/dircue/v2/internal/factcache"

// ValidateCacheDir resolves a cache path and rejects overlap with the source.
func ValidateCacheDir(root, cache string) (string, error) {
	return factcache.ValidateDir(root, cache)
}
