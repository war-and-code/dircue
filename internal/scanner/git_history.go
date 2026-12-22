package scanner

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/war-and-code/dircue/v2/third_party/go-git/plumbing"
	"github.com/war-and-code/dircue/v2/third_party/go-git/plumbing/cache"
	formatcfg "github.com/war-and-code/dircue/v2/third_party/go-git/plumbing/format/config"
	"github.com/war-and-code/dircue/v2/third_party/go-git/plumbing/object"
	"github.com/war-and-code/dircue/v2/third_party/go-git/plumbing/storer"
	"github.com/war-and-code/dircue/v2/third_party/go-git/storage/filesystem"
)

// LocalHistory exposes only the object and reference operations needed to
// select committed snapshots. It shares the scanner's revision semantics.
type LocalHistory struct{ storage *filesystem.Storage }

func OpenLocalHistory(root string) (*LocalHistory, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	repo, _, _, err := openLocalGitFilesystem(abs, false, true)
	if err != nil {
		return nil, err
	}
	if _, err := repo.Stat("objects/info/alternates"); !errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("history requires a self-contained object store")
	}
	s := filesystem.NewStorageWithOptions(repo, cache.NewObjectLRUDefault(), filesystem.Options{LargeObjectThreshold: ClassificationBytes, MaxOpenDescriptors: gitPackDescriptorLimit(1)})
	cfg, err := s.Config()
	if err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("read Git config: %w", err)
	}
	if cfg.Raw.Section("extensions").Options.Get("objectformat") == string(formatcfg.SHA256) {
		_ = s.Close()
		return nil, errors.New("unsupported Git object format sha256")
	}
	return &LocalHistory{s}, nil
}
func (h *LocalHistory) Close() error                              { return h.storage.Close() }
func (h *LocalHistory) References() (storer.ReferenceIter, error) { return h.storage.IterReferences() }
func (h *LocalHistory) Resolve(rev string) (plumbing.Hash, error) {
	return resolveLocalRevision(h.storage, rev)
}
func (h *LocalHistory) Commit(id plumbing.Hash) (*object.Commit, error) {
	return object.GetCommit(h.storage, id)
}
