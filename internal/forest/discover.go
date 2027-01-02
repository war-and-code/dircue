package forest

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/gitmeta"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing"
	gogitcache "github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/cache"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/object"
	gogitfs "github.com/war-and-code/dircue/v2/internal/third_party/go-git/storage/filesystem"
)

// RootKind describes the kind of a discovered root.
type RootKind string

const (
	RootMercurial    RootKind = "mercurial"
	RootSVN          RootKind = "svn"
	RootGitWorktree  RootKind = "git_worktree"
	RootGitBare      RootKind = "git_bare"
	RootGitSubmodule RootKind = "git_submodule"
)

// IdentityStatus records how well a root's identity was resolved.
type IdentityStatus string

const (
	IdentityResolved IdentityStatus = "resolved"
	IdentityUnknown  IdentityStatus = "unknown"
)

// Remote holds one stripped Git remote.
type Remote struct {
	Name     string  `json:"name"`
	Kind     string  `json:"kind,omitempty"`     // "local_path" when the URL is a local filesystem path
	URL      *string `json:"url"`                // nil when redacted (local path outside forest root)
	Redacted bool    `json:"redacted,omitempty"` // true when URL is a local path outside the forest root
}

// IsLocalRemoteURL reports whether u is a local filesystem path or a file:// URL.
func IsLocalRemoteURL(u string) bool {
	if strings.HasPrefix(u, "/") {
		return true
	}
	if strings.HasPrefix(u, "./") || strings.HasPrefix(u, "../") {
		return true
	}
	if strings.HasPrefix(u, "file://") {
		return true
	}
	// Windows absolute: C:/ or C:\ or UNC \\host\share
	if len(u) >= 3 && u[1] == ':' && (u[2] == '/' || u[2] == '\\') {
		return true
	}
	if strings.HasPrefix(u, "\\\\") {
		return true
	}
	return false
}

// resolveLocalRemotePath converts a local remote URL to an absolute filesystem path.
// baseDir is the working directory of the git root (not the .git dir).
func resolveLocalRemotePath(u, baseDir string) string {
	if strings.HasPrefix(u, "file://") {
		// file:///path → /path  OR  file://localhost/path → /path
		rest := strings.TrimPrefix(u, "file://")
		if strings.HasPrefix(rest, "/") {
			return filepath.FromSlash(rest)
		}
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			return filepath.FromSlash(rest[idx:])
		}
		return filepath.FromSlash(rest)
	}
	if filepath.IsAbs(u) {
		return filepath.FromSlash(u)
	}
	// relative path: resolve relative to the working directory
	return filepath.Clean(filepath.Join(baseDir, filepath.FromSlash(u)))
}

// ClassifyRemote inspects rem's URL for a local filesystem path and, if found,
// either converts it to a root-relative path (inside forestRootAbs) or redacts it.
// rootWorkdirAbs is the absolute path of the git working tree for this root.
func ClassifyRemote(rem Remote, forestRootAbs, rootWorkdirAbs string) Remote {
	if rem.URL == nil || !IsLocalRemoteURL(*rem.URL) {
		return rem
	}
	absPath := resolveLocalRemotePath(*rem.URL, rootWorkdirAbs)
	// Ensure forestRootAbs ends with separator for prefix check.
	rootPrefix := forestRootAbs
	if !strings.HasSuffix(rootPrefix, string(filepath.Separator)) {
		rootPrefix += string(filepath.Separator)
	}
	rem.Kind = "local_path"
	absPath = filepath.Clean(absPath)
	if strings.HasPrefix(absPath, rootPrefix) || absPath == forestRootAbs {
		rel, err := filepath.Rel(forestRootAbs, absPath)
		if err == nil {
			relSlash := filepath.ToSlash(rel)
			rem.URL = &relSlash
		} else {
			rem.URL = nil
			rem.Redacted = true
		}
	} else {
		rem.URL = nil
		rem.Redacted = true
	}
	return rem
}

// WorkingTreeCounts holds per-root filesystem entry counts for a working tree.
type WorkingTreeCounts struct {
	Regular     int64 // on-disk regular files, including those in unresolved worktrees
	WorkingOnly int64 // observed regular worktree paths absent from the committed tree
	Partial     bool
	Symlinks    int64 // symbolic links
	Special     int64 // FIFOs, sockets, devices
}

// CountWorkingTreeFiles walks dirPath inside root and counts filesystem entries by type.
// excludedForestPaths is a set of paths (relative to the forest root, using forward slashes)
// that should be skipped entirely (e.g., env tree directories inside this root).
func CountWorkingTreeFiles(ctx context.Context, root *os.Root, dirPath string, excludedForestPaths map[string]bool, head *HeadEntries) WorkingTreeCounts {
	var counts WorkingTreeCounts
	counts.Partial = head == nil || head.incomplete
	walkBounded(root, dirPath, discoveryEntryCap, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			counts.Partial = true
			return fs.SkipAll
		}
		if err != nil {
			counts.Partial = true
			return nil
		}
		if p == dirPath {
			return nil
		}
		name := path.Base(p)
		if excludedForestPaths[p] || name == ".git" || name == ".hg" || name == ".svn" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		typ := d.Type()
		switch {
		case typ&fs.ModeSymlink != 0:
			counts.Symlinks++
		case typ&(fs.ModeNamedPipe|fs.ModeSocket|fs.ModeDevice|fs.ModeCharDevice) != 0:
			counts.Special++
		case typ.IsRegular():
			counts.Regular++
			if head != nil && !head.incomplete {
				if _, found := head.files[strings.TrimPrefix(p, dirPath+"/")]; !found {
					counts.WorkingOnly++
				}
			}
		}
		return nil
	})
	return counts
}

// RootIdentity holds the resolved identity of a discovered Git root.
type RootIdentity struct {
	// Path is the root-relative path of this root (empty string = input root).
	Path string
	// Kind is the root type.
	Kind RootKind
	// HEAD is the branch name (e.g. "refs/heads/main") or "detached".
	HEAD string
	// Commit is the resolved HEAD commit object ID (hex).
	Commit string
	// Tree is the resolved HEAD tree object ID (hex).
	Tree string
	// CommitterTime is the committer timestamp of HEAD, as Unix seconds.
	CommitterTime int64
	// Remotes are the credential-stripped remote URLs.
	Remotes []Remote
	// SubmoduleOf is set when kind is git_submodule; it holds the parent path.
	SubmoduleOf string
	// IdentityStatus is "resolved" or "unknown".
	IdentityStatus IdentityStatus
	// IdentityReason explains an unknown identity.
	IdentityReason string
}

// DiscoverOptions controls root discovery.
type DiscoverOptions struct {
	Context  context.Context
	Extended bool
	// RootCap is the maximum number of roots to return. Default 1000.
	RootCap int
	// IncludeRemotes controls whether remotes are read from .git/config.
	IncludeRemotes bool
	// SummarizeTrees controls whether env trees are recognized and summarized.
	SummarizeTrees bool
	// EnvTreeCap is the max entries per env tree walk. Default 1_000_000.
	EnvTreeCap int64
}

// DiscoverResult holds the output of a forest discovery walk.
type DiscoverResult struct {
	Opaque []OpaqueBundle
	// Roots are the discovered repository roots, sorted by path.
	Roots []RootIdentity
	// EnvTrees are the summarized environment trees.
	EnvTrees []EnvTreeSummary
	// Partial is true when the root cap was reached.
	Partial bool
	// PartialReason explains why Partial is true.
	PartialReason string
}

const defaultRootCap = 1000
const discoveryEntryCap = 1_000_000

// DiscoverRoots walks the input directory (given by an *os.Root) and finds
// nested roots. Extended mode also checks bounded file signatures.
func DiscoverRoots(root *os.Root, opts DiscoverOptions) DiscoverResult {
	if opts.RootCap <= 0 {
		opts.RootCap = defaultRootCap
	}

	var result DiscoverResult
	addOpaque := func(bundle OpaqueBundle, done error) error {
		if len(result.Opaque) >= 4096 {
			result.Partial = true
			result.PartialReason = "opaque_bundle_limit"
			return fs.SkipAll
		}
		result.Opaque = append(result.Opaque, bundle)
		if bundle.Status != "complete" {
			result.Partial = true
			if result.PartialReason == "" {
				result.PartialReason = "opaque_bundle_incomplete"
			}
		}
		return done
	}
	rootSet := map[string]bool{}

	// Read submodule declarations from the root's .gitmodules if present.
	submodulePaths := readSubmodulePaths(root)

	// Perform a metadata-only walk.
	walkBounded(root, ".", discoveryEntryCap, func(p string, d fs.DirEntry, err error) error {
		if opts.Context != nil && opts.Context.Err() != nil {
			result.Partial = true
			result.PartialReason = "discovery_cancelled"
			return fs.SkipAll
		}
		if err == errEntryLimit {
			result.Partial = true
			result.PartialReason = "discovery_entry_limit"
			return fs.SkipAll
		}
		if err != nil {
			result.Partial = true
			if result.PartialReason == "" || result.PartialReason == "opaque_bundle_incomplete" {
				result.PartialReason = "discovery_read_error"
			}
			return nil
		}
		if !d.IsDir() {
			if opts.Extended && d.Type().IsRegular() {
				if o, ok := recognizeOpaqueFile(root, p); ok {
					return addOpaque(o, nil)
				}
			}
			return nil
		}
		if p == "." {
			return nil
		}

		name := path.Base(p)

		// Never descend into .git directories.
		if name == ".git" || opts.Extended && (name == ".hg" || name == ".svn") {
			return fs.SkipDir
		}

		if opts.Extended {
			if kind := opaqueKind(root, p); kind != "" {
				cap := opts.EnvTreeCap
				if cap <= 0 {
					cap = defaultEnvTreeEntryCap
				}
				return addOpaque(summarizeOpaque(root, p, kind, cap), fs.SkipDir)
			}
			if kind := nonGitKind(root, p); kind != "" {
				if _, isGit := metadata(root).GitDir(p); isGit {
					kind = ""
				}
				if kind != "" {
					if len(result.Roots) >= opts.RootCap {
						result.Partial = true
						result.PartialReason = "root_cap_reached"
						return fs.SkipAll
					}
					identity := RootIdentity{Path: p, Kind: kind, HEAD: "unknown", Remotes: []Remote{}, IdentityStatus: IdentityUnknown, IdentityReason: "vcs_not_git"}
					if kind == RootMercurial && opts.IncludeRemotes {
						identity.Remotes = mercurialRemotes(root, p)
					}
					result.Roots = append(result.Roots, identity)
					rootSet[p] = true
					return nil
				}
			}
		}
		// Check for env trees and skip them.
		if opts.SummarizeTrees {
			if match := CheckEnvTree(root, p); match != nil {
				summary := SummarizeEnvTree(root, *match, opts.EnvTreeCap)
				result.EnvTrees = append(result.EnvTrees, summary)
				return fs.SkipDir
			}
		}

		// Check for a Git working tree (.git directory or .git file).
		if gitDir, ok := metadata(root).GitDir(p); ok {
			if len(result.Roots) >= opts.RootCap {
				result.Partial = true
				result.PartialReason = "root_cap_reached"
				return fs.SkipAll
			}
			kind := RootGitWorktree
			submoduleOf := ""
			if submodulePaths[p] || strings.Contains("/"+gitDir, "/.git/modules/") {
				kind = RootGitSubmodule
				submoduleOf = parentRootPath(p, rootSet)
			}
			ident := resolveRootIdentity(root, p, gitDir, kind, submoduleOf, opts)
			result.Roots = append(result.Roots, ident)
			rootSet[p] = true
			// Still descend to find nested roots within this working tree.
			return nil
		}

		// Check for a bare repository.
		if isBareGitDir(root, p) {
			if len(result.Roots) >= opts.RootCap {
				result.Partial = true
				result.PartialReason = "root_cap_reached"
				return fs.SkipAll
			}
			ident := resolveRootIdentity(root, p, p, RootGitBare, "", opts)
			result.Roots = append(result.Roots, ident)
			rootSet[p] = true
			return fs.SkipDir // don't descend into bare repo internals
		}

		return nil
	})

	// Sort roots by path for determinism.
	sort.Slice(result.Roots, func(i, j int) bool {
		return result.Roots[i].Path < result.Roots[j].Path
	})

	return result
}

func metadata(root *os.Root) gitmeta.Reader {
	return gitmeta.Reader{Root: root, Read: readSmallFile}
}

// isBareGitDir returns true when dir looks like a bare Git repository.
func isBareGitDir(root *os.Root, dir string) bool {
	head, headErr := root.Lstat(path.Join(dir, "HEAD"))
	if headErr != nil || !head.Mode().IsRegular() {
		return false
	}
	objects, objErr := root.Lstat(path.Join(dir, "objects"))
	if objErr != nil || !objects.IsDir() {
		return false
	}
	refs, refsErr := root.Lstat(path.Join(dir, "refs"))
	return refsErr == nil && refs.IsDir()
}

// resolveRootIdentity resolves the identity of a discovered root.
func resolveRootIdentity(root *os.Root, dirPath, gitDir string, kind RootKind, submoduleOf string, opts DiscoverOptions) RootIdentity {
	ident := RootIdentity{
		Path:        dirPath,
		HEAD:        "unknown",
		Kind:        kind,
		SubmoduleOf: submoduleOf,
		Remotes:     []Remote{},
	}

	common, ok := metadata(root).CommonDir(gitDir, kind == RootGitBare)
	if !ok {
		ident.IdentityStatus = IdentityUnknown
		ident.IdentityReason = "commondir_invalid"
		return ident
	}
	// Always read remotes when requested, regardless of HEAD resolution.
	if opts.IncludeRemotes {
		ident.Remotes = readRemotes(root, common)
	}

	// Read HEAD to determine branch or detached state.
	headData, err := readSmallFile(root, path.Join(gitDir, "HEAD"), 64<<10)
	if err != nil {
		ident.IdentityStatus = IdentityUnknown
		ident.IdentityReason = "head_unreadable"
		return ident
	}
	headStr := strings.TrimSpace(string(headData))
	if ref, ok := strings.CutPrefix(headStr, "ref:"); ok {
		if candidate := strings.TrimSpace(ref); strings.HasPrefix(candidate, "refs/") && plumbing.ReferenceName(candidate).Validate() == nil {
			ident.HEAD = candidate
		}
	} else if headStr == "" {
		ident.IdentityStatus = IdentityUnknown
		ident.IdentityReason = "head_empty"
		return ident
	} else {
		// Bare hash = detached HEAD.
		ident.HEAD = "detached"
	}

	// Resolve the commit via metadata reads only (no git execution).
	commitHash, err := metadata(root).ResolveHEAD(gitDir, common, headStr, 40, 8<<20)
	if err != nil {
		ident.IdentityStatus = IdentityUnknown
		ident.IdentityReason = "head_unresolvable"
		return ident
	}
	ident.Commit = commitHash

	// Read the commit object to get tree hash and committer time.
	treeHash, committerTime, detailErr := readCommitDetails(root, common, commitHash)
	if detailErr != nil {
		ident.IdentityStatus = IdentityUnknown
		ident.IdentityReason = "commit_object_uninspected"
		return ident
	}
	ident.Tree = treeHash
	ident.CommitterTime = committerTime
	ident.IdentityStatus = IdentityResolved
	return ident
}

// readCommitDetails opens confined read-only Git storage and reads the
// commit object to extract the tree hash and committer Unix timestamp.
// It never executes git and uses no network access.
func readCommitDetails(root *os.Root, gitDir, commitHex string) (treeHex string, unixTime int64, err error) {
	if _, err := root.Lstat(path.Join(gitDir, "objects/info/alternates")); !os.IsNotExist(err) {
		return "", 0, fs.ErrInvalid
	}
	repoFS := &forestReadFS{root: root, base: gitDir}
	storage := gogitfs.NewStorageWithOptions(repoFS, gogitcache.NewObjectLRUDefault(), gogitfs.Options{LargeObjectThreshold: 1})
	defer storage.Close()
	hash := plumbing.NewHash(commitHex)
	size, sizeErr := storage.EncodedObjectSize(hash)
	if sizeErr != nil || size < 1 || size > 1<<20 {
		return "", 0, fs.ErrInvalid
	}
	encoded, err := storage.EncodedObject(plumbing.CommitObject, hash)
	if err != nil {
		return "", 0, err
	}
	reader, err := encoded.Reader()
	if err != nil {
		return "", 0, err
	}
	defer reader.Close()
	// Bound the decoded stream as well as the advertised size and reject
	// content that does not match the selected object ID.
	var content plumbing.MemoryObject
	content.SetType(plumbing.CommitObject)
	n, err := io.Copy(&content, io.LimitReader(reader, size+1))
	if err != nil || n != size || content.Hash() != hash {
		return "", 0, fs.ErrInvalid
	}
	commit, err := object.DecodeCommit(storage, &content)
	if err != nil || commit.TreeHash.IsZero() {
		return "", 0, fs.ErrInvalid
	}
	return commit.TreeHash.String(), commit.Committer.When.Unix(), nil
}

// readSmallFile reads a file from root, bounded to maxBytes.
func readSmallFile(root *os.Root, name string, maxBytes int64) ([]byte, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fs.ErrInvalid
	}
	f, err := openForestFile(root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return nil, fs.ErrInvalid
	}
	if info.Size() < 0 || info.Size() > maxBytes {
		return nil, fs.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes || int64(len(data)) != info.Size() {
		return nil, fs.ErrInvalid
	}
	return data, nil
}

// readRemotes parses the [remote] sections from .git/config and returns
// credential-stripped remote entries.
func readRemotes(root *os.Root, common string) []Remote {
	configData, err := readSmallFile(root, path.Join(common, "config"), 64<<10)
	if err != nil {
		return []Remote{}
	}
	return parseGitConfigRemotes(configData)
}

// parseGitConfigRemotes parses remote sections from git config data.
// It reads only url = lines inside [remote "name"] sections.
func parseGitConfigRemotes(data []byte) []Remote {
	var remotes []Remote
	seen := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	currentRemote := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[remote ") && strings.HasSuffix(line, "]") {
			// Parse [remote "name"]
			inner := line[len(`[remote `):]
			inner = strings.TrimSuffix(inner, "]")
			inner = strings.Trim(inner, `"`)
			currentRemote = inner
		} else if strings.HasPrefix(line, "[") {
			currentRemote = ""
		} else if currentRemote != "" {
			key, value, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			key = strings.TrimSpace(key)
			value = strings.TrimSpace(value)
			if key == "url" && !seen[currentRemote] {
				seen[currentRemote] = true
				stripped := StripCredentials(value)
				remotes = append(remotes, Remote{Name: currentRemote, URL: &stripped})
			}
		}
	}
	// Sort for determinism.
	sort.Slice(remotes, func(i, j int) bool {
		return remotes[i].Name < remotes[j].Name
	})
	return remotes
}

// readSubmodulePaths records declarations on the input directory itself.
func readSubmodulePaths(root *os.Root) map[string]bool {
	data, err := readSmallFile(root, ".gitmodules", 1<<20)
	if err != nil {
		return nil
	}
	paths := map[string]bool{}
	for line := range strings.SplitSeq(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if p := strings.TrimSpace(value); ok && strings.TrimSpace(key) == "path" && memberPath(p) {
			paths[p] = true
		}
	}
	return paths
}

// parentRootPath returns the path of the most-specific ancestor root that
// contains p. Returns "" when none is found.
func parentRootPath(p string, rootSet map[string]bool) string {
	dir := path.Dir(p)
	for dir != "." && dir != "" {
		if rootSet[dir] {
			return dir
		}
		dir = path.Dir(dir)
	}
	return ""
}
