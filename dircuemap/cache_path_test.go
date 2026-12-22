package dircuemap

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCacheOutsideSelectedRoot(t *testing.T) {
	root := t.TempDir()
	if _, err := safeCacheDir(root, filepath.Join(root, "cache")); err == nil {
		t.Fatal("cache inside source accepted")
	}
	outside := t.TempDir()
	if _, err := safeCacheDir(root, filepath.Join(outside, "cache")); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(outside, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := safeCacheDir(root, filepath.Join(alias, "cache")); err == nil {
		t.Fatal("symlink into source accepted")
	}
}
