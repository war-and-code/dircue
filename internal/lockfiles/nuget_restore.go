package lockfiles

import (
	"context"
	"math"
	"path"

	"github.com/war-and-code/dircue/v2/internal/declarations"
)

// NuGetFile is one selected file that the caller already holds.
type NuGetFile struct {
	Data []byte
	// Unread means that the file exists but its content is not available.
	Unread bool
	// NonRegular means a symbolic link or another special file.
	NonRegular bool
}

// NuGetSource is the input of EvaluateNuGet.
type NuGetSource struct {
	Files map[string]NuGetFile
	// Complete means that no file that Listed accepts was left out of Files.
	Complete bool
	// Listed reports whether Files would contain a path if it existed.
	Listed func(string) bool
	// Work bounds the evaluated elements. It is updated.
	Work *int
}

// NuGetProject is what the static evaluation shows about one project's restore.
// State and LockPath follow the same rules as a lockfile Context.
type NuGetProject struct {
	State, Reason string
	// LockPath is the observed lockfile.
	LockPath string
	// Paths names each file that restore could write, when all are known.
	Paths []string
	// Conventional means that no setting names another lockfile.
	Conventional bool
	// Packages and PackagesUnknown describe the PackageReference items.
	Packages, PackagesUnknown bool
	// LockingEnabled is the value of RestorePackagesWithLockFile.
	LockingEnabled, LockingUnresolved bool
	// Unread means that a file which takes part in the evaluation was not read.
	Unread bool
}

func portableLockPath(p string) bool {
	drive := len(p) > 1 && p[1] == ':' && (p[0]|0x20) >= 'a' && (p[0]|0x20) <= 'z' && (len(p) == 2 || p[2] == '/')
	return !drive && validRelative(p)
}

// EvaluateNuGet applies the static MSBuild evaluation behind lockfile contexts
// to files in memory. Every project counts as a possible lockfile owner.
func EvaluateNuGet(ctx context.Context, src NuGetSource, projects []string) (map[string]NuGetProject, error) {
	files := make(map[string]File, len(src.Files))
	reads := map[string]selectedFileRead{}
	for name, f := range src.Files {
		files[name] = File{Path: name, Size: int64(len(f.Data)), NonRegular: f.NonRegular}
		if f.Unread {
			reads[name] = selectedFileRead{reason: "nuget-selected-input-unavailable"}
		}
	}
	index := newNuGetFileIndex(files, src.Complete)
	read := int64(0)
	w := &nugetWalker{
		ctx: ctx, index: index, inputBytes: &read, reads: reads, parsed: map[string]*nugetParsed{}, globalSDKs: map[string]nugetGlobalSDKParse{}, work: src.Work,
		limits:   Limits{FileBytes: DefaultMaxFileBytes, InputBytes: math.MaxInt64},
		unlisted: func(p string) bool { return src.Listed != nil && !src.Listed(p) },
		in: Input{ReadSelected: func(_ context.Context, name string, _ int64) ([]byte, int64, error) {
			data := src.Files[name].Data
			return data, int64(len(data)), nil
		}},
	}
	evals := make(map[string]*nugetEval, len(projects))
	for _, name := range projects {
		e, err := w.evaluate(name)
		if err != nil {
			return nil, err
		}
		evals[name] = e
	}
	claims := newNuGetClaims(evals, index)
	claims.work = src.Work
	omissions := omissionScope{declarations: src.Complete, attributed: src.Complete}
	out := make(map[string]NuGetProject, len(projects))
	for _, name := range projects {
		e := evals[name]
		rec := declarations.ProjectRecord{Project: declarations.Project{ID: name, Root: path.Dir(name)}, Parsed: !e.projectUnreadable, Complete: !e.projectUnreadable}
		a, _, _ := associateNuGetStatic(rec, e, claims, index, omissions, src.Complete)
		p := NuGetProject{State: a.state, Reason: a.reason, Conventional: true, Unread: e.unread || e.uninspected,
			LockingEnabled: e.locking.enabled, LockingUnresolved: e.locking.unresolved || len(e.unmodeled)+len(e.invalid) > 0}
		if a.state == "observed" || a.reason == "ambiguous-nuget-lockfile-owner" {
			p.LockPath = a.lockPath
		}
		open := false
		for _, v := range e.finalLock() {
			switch v.kind {
			case nugetLockDefault:
				p.Paths = append(p.Paths, path.Join(path.Dir(name), "packages.lock.json"))
			case nugetLockLiteral:
				p.Conventional = false
				p.Paths = append(p.Paths, v.value)
				// A report cannot name a path with a backslash or a drive, so the
				// inventory would not list the file either.
				unportable := !portableLockPath(v.value)
				open = open || unportable
				if (unportable || w.unlisted(v.value)) && a.state == "missing" {
					p.State, p.Reason = "indeterminate", "nuget-custom-lock-path-unresolved"
				}
			case nugetLockPattern, nugetLockOutside, nugetLockOpen:
				p.Conventional, open = false, true
			case nugetLockUnmodeled:
				open = true
			}
		}
		if open {
			p.Paths = nil
		}
		p.Packages = len(e.ids) > 0 || len(e.idsDynamic) > 0
		p.PackagesUnknown = !p.Packages && (len(e.unmodeled) > 0 || len(e.invalid) > 0)
		out[name] = p
	}
	return out, nil
}
