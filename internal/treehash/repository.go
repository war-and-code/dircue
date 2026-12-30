package treehash

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"

	"github.com/war-and-code/dircue/v2/internal/gitmeta"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/filemode"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/format/index"
)

const (
	maxMetadataBytes = 64 << 10
	maxIndexBytes    = 256 << 20
)

// readSmall reads a bounded regular file inside root.
func readSmall(root *os.Root, name string, limit int64) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", name, limit)
	}
	f, err := openRegular(root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", name, limit)
	}
	return data, nil
}

func metadata(root *os.Root) gitmeta.Reader {
	return gitmeta.Reader{Root: root, Read: readSmall}
}

// repositoryIndex is the subset of a root repository's index that changes
// what "git add -A" records: tracked paths are never ignored, uninitialized
// submodules keep their recorded gitlink, and sparse entries stay recorded.
type repositoryIndex struct {
	tracked      map[string]bool
	blobs        map[string]string // path -> indexed blob ID (stage 0)
	trackedDirs  map[string]bool
	gitlinks     map[string]string
	skipWorktree int
}

// readRepositoryIndex decodes $GIT_DIR/index for a SHA-1 repository. It is
// bounded and returns an error for anything it cannot interpret exactly.
func readRepositoryIndex(root *os.Root, gitDir, common string) (idx *repositoryIndex, err error) {
	config, _ := readSmall(root, path.Join(common, "config"), maxMetadataBytes)
	lower := bytes.ToLower(config)
	if bytes.Contains(lower, []byte("objectformat")) && bytes.Contains(lower, []byte("sha256")) {
		return nil, errors.New("repository object format is not SHA-1")
	}
	data, err := readSmall(root, path.Join(gitDir, "index"), maxIndexBytes)
	if err != nil {
		return nil, err
	}
	defer func() {
		if r := recover(); r != nil {
			idx, err = nil, fmt.Errorf("index decode failed: %v", r)
		}
	}()
	var decoded index.Index
	if err := index.NewDecoder(bytes.NewReader(data)).Decode(&decoded); err != nil {
		return nil, err
	}
	out := &repositoryIndex{tracked: map[string]bool{}, blobs: map[string]string{}, trackedDirs: map[string]bool{}, gitlinks: map[string]string{}}
	for _, e := range decoded.Entries {
		name := e.Name
		out.tracked[name] = true
		// Stage 0 is a normal, merged entry. go-git names stage 1 "Merged",
		// but its decoder stores the raw stage bits, so compare with zero.
		if e.Stage == 0 && e.Mode != filemode.Submodule {
			out.blobs[name] = e.Hash.String()
		}
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if out.trackedDirs[dir] {
				break
			}
			out.trackedDirs[dir] = true
		}
		if e.Mode == filemode.Submodule {
			out.gitlinks[name] = e.Hash.String()
		}
		if e.SkipWorktree {
			out.skipWorktree++
		}
	}
	return out, nil
}
