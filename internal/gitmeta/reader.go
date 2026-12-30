// Package gitmeta resolves confined Git directory pointers and HEAD references
// consistently for forest discovery and directory digests.
package gitmeta

import (
	"bytes"
	"encoding/hex"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing"
)

// Reader uses the caller's bounded regular-file reader inside Root.
type Reader struct {
	Root *os.Root
	Read func(*os.Root, string, int64) ([]byte, error)
}

// GitDir returns the root-relative git directory for a working
// tree at dir, following a .git file pointer if needed. It only uses
// metadata reads confined to root.
func (r Reader) GitDir(dir string) (string, bool) {
	dotgit := path.Join(dir, ".git")
	info, err := r.Root.Lstat(dotgit)
	if err != nil {
		return "", false
	}
	if info.IsDir() {
		return dotgit, true
	}
	if !info.Mode().IsRegular() {
		return "", false
	}
	// .git file: read the gitdir pointer.
	data, err := r.Read(r.Root, dotgit, 4096)
	if err != nil {
		return "", false
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok {
		return "", false
	}
	resolved, ok := metadataDirectory(r.Root, dir, target)
	return resolved, ok && resolved != dir
}

// Git directory pointers may lead to sibling worktrees inside the selected root.
func metadataDirectory(root *os.Root, base, target string) (string, bool) {
	target = strings.TrimSpace(target)
	if target == "" || path.IsAbs(target) || strings.ContainsAny(target, "\\:\r\n\x00") {
		return "", false
	}
	resolved := path.Join(base, target)
	if !filepath.IsLocal(resolved) {
		return "", false
	}
	info, err := root.Lstat(resolved)
	if err != nil || !info.IsDir() {
		return "", false
	}
	return resolved, true
}

// ResolveHEAD resolves the selected HEAD using loose and packed refs.
func (r Reader) ResolveHEAD(gitDir, common, head string, hexLen int, packedLimit int64) (string, error) {
	if hexLen != 40 && hexLen != 64 {
		return "", fs.ErrInvalid
	}
	validID := func(s string) bool {
		// Git reserves the all-zero object ID to indicate absence.
		if len(s) != hexLen || strings.Trim(s, "0") == "" {
			return false
		}
		_, err := hex.DecodeString(s)
		return err == nil
	}
	for depth := 0; ; depth++ {
		ref, symbolic := strings.CutPrefix(head, "ref:")
		if !symbolic {
			if validID(head) {
				return strings.ToLower(head), nil
			}
			return "", fs.ErrInvalid
		}
		ref = strings.TrimSpace(ref)
		if depth == 8 || !strings.HasPrefix(ref, "refs/") || plumbing.ReferenceName(ref).Validate() != nil {
			return "", fs.ErrInvalid
		}
		// Shared refs belong to the common directory. Worktree-private
		// refs never fall through to the shared packed-refs file.
		private := strings.HasPrefix(ref, "refs/bisect/") || strings.HasPrefix(ref, "refs/worktree/") || strings.HasPrefix(ref, "refs/rewritten/")
		dir := common
		if private {
			dir = gitDir
		}
		loose, err := r.Read(r.Root, path.Join(dir, ref), 64<<10)
		if err == nil {
			head = strings.TrimSpace(string(loose))
			continue
		}
		if private || !os.IsNotExist(err) {
			return "", err
		}
		packed, err := r.Read(r.Root, path.Join(common, "packed-refs"), packedLimit)
		if err != nil {
			return "", err
		}
		var found string
		for line := range bytes.Lines(packed) {
			id, name, ok := bytes.Cut(bytes.TrimSpace(line), []byte(" "))
			if !ok || string(name) != ref {
				continue
			}
			if found != "" || !validID(string(id)) {
				return "", fs.ErrInvalid
			}
			found = strings.ToLower(string(id))
		}
		if found == "" {
			return "", fs.ErrInvalid
		}
		return found, nil
	}
}

// CommonDir follows a linked worktree pointer. Only a missing marker
// allows using the local store in place of the common directory.
func (r Reader) CommonDir(gitDir string, bare bool) (string, bool) {
	data, err := r.Read(r.Root, path.Join(gitDir, "commondir"), 4096)
	if os.IsNotExist(err) {
		return gitDir, true
	}
	if err != nil || bare {
		return "", false
	}
	return metadataDirectory(r.Root, gitDir, string(data))
}
