package scanner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/cache"
	formatcfg "github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/format/config"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/object"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/storer"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/storage/filesystem"
)

// LocalHistory exposes only the object and reference operations needed to
// select committed snapshots. It shares the scanner's revision semantics.
type LocalHistory struct {
	storage *filesystem.Storage
	shallow map[plumbing.Hash]bool
}

func OpenLocalHistory(ctx context.Context, root string) (*LocalHistory, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	gitdir := filepath.Join(abs, ".git")
	info, err := os.Lstat(gitdir)
	if os.IsNotExist(err) && isBareGitDirectory(abs) {
		gitdir = abs
	} else if err != nil || !info.IsDir() {
		return nil, errors.New("history requires a self-contained .git directory or bare repository")
	}
	shallow, err := auditHistoryMetadata(ctx, gitdir)
	if err != nil {
		return nil, fmt.Errorf("inspect Git metadata: %w", err)
	}
	repo, _, _, err := openLocalGitFilesystem(abs, false, abs)
	if err != nil {
		return nil, err
	}
	s := filesystem.NewStorageWithOptions(repo, cache.NewObjectLRUDefault(), filesystem.Options{LargeObjectThreshold: ClassificationBytes, MaxOpenDescriptors: gitPackDescriptorLimit(1)})
	cfg, err := s.Config()
	if err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("read Git config: %w", err)
	}
	switch strings.ToLower(cfg.Raw.Section("extensions").Options.Get("objectformat")) {
	case "", "sha1":
	case string(formatcfg.SHA256):
		_ = s.Close()
		return nil, errors.New("unsupported Git object format sha256")
	default:
		_ = s.Close()
		return nil, errors.New("unsupported Git object format")
	}
	return &LocalHistory{storage: s, shallow: shallow}, nil
}

// Bound reference materialization before opening the iterator. Leave the
// actual object inventory to the scanner's confined, on-demand reader.
func auditHistoryMetadata(ctx context.Context, gitdir string) (map[plumbing.Hash]bool, error) {
	root, err := os.OpenRoot(gitdir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, name := range []string{"objects", "objects/info", "objects/pack", "refs"} {
		info, err := root.Lstat(name)
		if name != "objects" && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() {
			return nil, errors.New("history requires local Git object and reference directories")
		}
	}
	for _, marker := range []struct {
		name string
		max  int64
	}{{"HEAD", 4096}, {"MERGE_HEAD", 4096}, {"config", 1 << 20}, {"packed-refs", 16 << 20}} {
		info, err := root.Lstat(marker.name)
		if marker.name != "HEAD" && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > marker.max {
			return nil, fmt.Errorf("Git %s must be a regular file of at most %d bytes", marker.name, marker.max)
		}
	}
	for _, marker := range []string{"commondir", "objects/info/alternates"} {
		if _, err := root.Lstat(marker); !errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("history requires self-contained Git metadata and objects")
		}
	}
	budget := refBudget{entries: 200_000, bytes: 16 << 20}
	if err := budget.audit(ctx, root, "refs", 0); err != nil {
		return nil, err
	}
	data, tooLarge, err := readBounded(root, "shallow", 1<<20)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if tooLarge {
		return nil, errors.New("Git shallow boundaries exceed byte limit")
	}
	shallow := make(map[plumbing.Hash]bool)
	for line := range bytes.Lines(data) {
		value := string(bytes.TrimRight(line, "\r\n"))
		if !fullSHA1(value) || plumbing.NewHash(value) == plumbing.ZeroHash {
			return nil, errors.New("invalid Git shallow boundary")
		}
		shallow[plumbing.NewHash(value)] = true
	}
	return shallow, nil
}

type refBudget struct {
	entries int
	bytes   int64
}

func (b *refBudget) audit(ctx context.Context, root *os.Root, rel string, depth int) error {
	if depth > 64 {
		return errors.New("Git reference nesting exceeds limit")
	}
	dir, err := root.Open(rel)
	if depth == 0 && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := dir.ReadDir(128)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		b.entries -= len(entries)
		if b.entries < 0 {
			return errors.New("Git reference inventory exceeds limit")
		}
		for _, d := range entries {
			if d.IsDir() {
				if err := b.audit(ctx, root, filepath.Join(rel, d.Name()), depth+1); err != nil {
					return err
				}
				continue
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Size() > 4096 || info.Size() > b.bytes {
				return errors.New("Git reference is not regular or exceeds byte limit")
			}
			b.bytes -= info.Size()
		}
	}
}

func (h *LocalHistory) Close() error                              { return h.storage.Close() }
func (h *LocalHistory) References() (storer.ReferenceIter, error) { return h.storage.IterReferences() }
func (h *LocalHistory) Resolve(rev string) (plumbing.Hash, error) {
	return resolveLocalRevision(h.storage, rev, h.shallow)
}
func (h *LocalHistory) Commit(id plumbing.Hash) (*object.Commit, error) {
	return object.GetCommit(h.storage, id)
}
func (h *LocalHistory) ShallowBoundary(id plumbing.Hash) bool {
	return h.shallow[id]
}
func (h *LocalHistory) IsShallow() bool { return len(h.shallow) != 0 }
