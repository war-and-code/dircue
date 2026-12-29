package dircuemap

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCacheOutsideSelectedRoot(t *testing.T) {
	root := t.TempDir()
	if _, err := ValidateCacheDir(root, filepath.Join(root, "cache")); err == nil {
		t.Fatal("cache inside source accepted")
	}
	outside := t.TempDir()
	if _, err := ValidateCacheDir(root, filepath.Join(outside, "cache")); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(outside, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateCacheDir(root, filepath.Join(alias, "cache")); err == nil {
		t.Fatal("symlink into source accepted")
	}
}

func TestCacheMayNotOwnSourceShard(t *testing.T) {
	cache := t.TempDir()
	root := filepath.Join(cache, "ab")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateCacheDir(root, cache); err == nil {
		t.Fatal("cache containing selected source accepted")
	}
}
