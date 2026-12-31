package resolution

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"path"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/ecosystems"
	"github.com/war-and-code/dircue/v2/internal/lockfiles"
	"github.com/war-and-code/dircue/v2/internal/resolutionrules"
	"gopkg.in/yaml.v3"
)

// IsAdapterLock identifies lock inputs that need a digest and at most one
// bounded syntax check. No adapter needs to retain their full contents.
func IsAdapterLock(name string) bool {
	b := path.Base(name)
	switch b {
	case "package-lock.yml", ".terraform.lock.hcl", "Chart.lock", "Package.resolved", "mix.lock", "composer.lock", "Cargo.lock", "package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb", "Pipfile.lock", "uv.lock", "poetry.lock", "pdm.lock", "Gemfile.lock", "gems.locked", "requirements.lock", "requirements-dev.lock", "pubspec.lock", "go.sum", "go.work.sum":
		return true
	}
	if gradleLockfile(name) || lockfiles.IsNuGetLockCandidateName(b) || resolutionrules.Pylock(b) {
		return true
	}
	switch ecosystems.RoleOf(name) {
	case ecosystems.Lockfile, ecosystems.Companion:
		return true
	case ecosystems.Manifest, ecosystems.Config:
		return false
	}
	return unrecognizedLock(name)
}

// unrecognizedLock finds a lockfile name that no rule covers. Reporting it
// shows that a repository uses a package manager dircue does not know.
func unrecognizedLock(name string) bool {
	return ecosystems.LooksLikeLock(name)
}

// ObserveLock consumes a complete selected read while it is available. The
// scanner can discard the buffer immediately, even for a shared lockfile.
func ObserveLock(name string, data []byte) AdapterFile {
	sum := sha256.Sum256(data)
	f := AdapterFile{Path: name, Status: "complete", SHA256: hex.EncodeToString(sum[:])}
	f.compactLock(data)
	return f
}

// ReadLock hashes a selected directory file in one pass. Only syntax
// readers need a temporary buffer. The extra byte detects a growing file.
func ReadLock(name string, r io.Reader, size int64) (AdapterFile, error) {
	if size < 0 || size > MaxLockfileBytes {
		return AdapterFile{Path: name, Status: "oversize"}, nil
	}
	h := sha256.New()
	var dst io.Writer = h
	var buf bytes.Buffer
	check := lockSyntax(name)
	if check != nil {
		buf.Grow(int(size))
		dst = io.MultiWriter(h, &buf)
	}
	n, err := io.Copy(dst, io.LimitReader(r, size+1))
	if err != nil {
		return AdapterFile{Path: name, Status: "unreadable"}, err
	}
	if n != size {
		return AdapterFile{Path: name, Status: "changed"}, nil
	}
	f := AdapterFile{Path: name, Status: "complete", SHA256: hex.EncodeToString(h.Sum(nil)), compact: true}
	if check != nil {
		f.lockReason = check(buf.Bytes())
		if lockfiles.IsNuGetLockCandidateName(path.Base(name)) {
			f.nugetLock = readNuGetLock(buf.Bytes(), f.lockReason)
		}
	}
	return f, nil
}

func (f *AdapterFile) compactLock(data []byte) {
	f.Data = nil
	f.compact = true
	if check := lockSyntax(f.Path); check != nil {
		f.lockReason = check(data)
		if lockfiles.IsNuGetLockCandidateName(path.Base(f.Path)) {
			f.nugetLock = readNuGetLock(data, f.lockReason)
		}
	}
}

func lockSyntax(name string) func([]byte) string {
	b := path.Base(name)
	switch {
	case b == "package-lock.json" || b == "npm-shrinkwrap.json" || lockfiles.IsNuGetLockCandidateName(b):
		return func(data []byte) string {
			_, _, reason := lockfiles.InspectResolutionSyntax(name, data)
			return reason
		}
	case b == "yarn.lock":
		return func(data []byte) string {
			if yarnLockHeader(data) {
				return ""
			}
			return "unsupported_lockfile_syntax"
		}
	case b == "pubspec.lock" || b == "pnpm-lock.yaml":
		return func(data []byte) string {
			root, err := parseBoundedYAML(data, 250000)
			if err == nil && validYAMLLock(root, b) {
				return ""
			}
			return "unsupported_lockfile_syntax"
		}
	case b == "uv.lock" || b == "poetry.lock":
		return func(data []byte) string {
			if declarations.ValidateLockTOML(data) == nil {
				return ""
			}
			return "unsupported_lockfile_syntax"
		}
	default:
		return nil
	}
}

// The bounded walk has already validated the tree and checked duplicate keys.
// Decoding a whole mapping again would compare every pair of package names.
func validYAMLLock(mapping *yaml.Node, name string) bool {
	field := "packages"
	if name == "pnpm-lock.yaml" {
		field = "lockfileVersion"
	}
	var selected *yaml.Node
	for i := 0; i < len(mapping.Content); i += 2 {
		k := mapping.Content[i]
		key := k.Value
		if k.ShortTag() == "!!binary" && k.Decode(&key) != nil {
			return false
		}
		if key == field {
			selected = mapping.Content[i+1]
		}
	}
	if selected == nil {
		return false
	}
	if name == "pnpm-lock.yaml" {
		return selected.Kind != yaml.ScalarNode || selected.ShortTag() != "!!null"
	}
	if selected.Kind != yaml.MappingNode {
		return false
	}
	for j := 0; j < len(selected.Content); j += 2 {
		if selected.Content[j].ShortTag() != "!!str" {
			return false
		}
	}
	return true
}
