package upstreamaudit

import (
	"bytes"
	"compress/zlib"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

type trackedFS struct {
	billy.Filesystem
	files []*trackedFile
}
type trackedFile struct {
	billy.File
	closed bool
}

func (f *trackedFile) Close() error { f.closed = true; return f.File.Close() }
func (f *trackedFS) Open(name string) (billy.File, error) {
	file, err := f.Filesystem.Open(name)
	if err != nil {
		return nil, err
	}
	v := &trackedFile{File: file}
	f.files = append(f.files, v)
	return v, nil
}
func TestReleasedLooseSizeRetirementGate(t *testing.T) {
	root := t.TempDir()
	hash := plumbing.NewHash("0123456789012345678901234567890123456789")
	filename := filepath.Join(root, "objects", "01", hash.String()[2:])
	if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	z := zlib.NewWriter(&out)
	_, _ = z.Write([]byte("blob 3\x00abc"))
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, out.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	fs := &trackedFS{Filesystem: osfs.New(root)}
	t.Cleanup(func() {
		for _, f := range fs.files {
			if !f.closed {
				_ = f.File.Close()
			}
		}
	})
	storage := filesystem.NewStorage(fs, cache.NewObjectLRUDefault())
	size, err := storage.EncodedObjectSize(hash)
	if err != nil || size != 3 {
		t.Fatalf("size=%d err=%v", size, err)
	}
	if len(fs.files) != 1 {
		t.Fatalf("opened %d files", len(fs.files))
	}
	if !fs.files[0].closed {
		if os.Getenv("DIRCUE_UPSTREAM_RETIREMENT_GATE") == "1" {
			t.Fatal("upstream leaves loose object file open")
		}
		t.Log("retained divergence: upstream leaves loose object file open")
	}
}
