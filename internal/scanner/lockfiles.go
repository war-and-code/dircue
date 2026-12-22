package scanner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/lockfiles"
	"github.com/war-and-code/dircue/v2/internal/profile"
)

// lockfileAccumulator retains selected configuration readers, never paths
// to reopen through a different source selection.
type lockfileAccumulator struct {
	limits            lockfiles.Limits
	jobs              map[string]job
	files             map[string]lockfiles.File
	selected          map[string]lockfiles.File
	selectedComplete  bool
	maxFileBytes      int64
	inventoryComplete bool
	inventoryOmission string
	errorPolicy       string
	workspaceLocks    bool
}

func newLockfileAccumulator(opts Options) *lockfileAccumulator {
	if !opts.Lockfiles {
		return nil
	}
	return &lockfileAccumulator{limits: opts.LockfileLimits, jobs: make(map[string]job), files: make(map[string]lockfiles.File), selected: make(map[string]lockfiles.File), selectedComplete: true, maxFileBytes: opts.MaxFileBytes, inventoryComplete: true, errorPolicy: string(opts.ErrorPolicy), workspaceLocks: opts.NPMWorkspaceLocks || opts.Assessment}
}

func (a *lockfileAccumulator) add(value result) error {
	for _, warning := range value.warnings {
		if warning.Code == "tree_size_limit" {
			a.inventoryComplete = false
			a.selectedComplete = false
			a.inventoryOmission = "tree_size_limit"
		}
	}
	base := path.Base(value.path)
	nugetBase := strings.ToLower(base)
	lockCandidate := base == "package-lock.json" || base == "npm-shrinkwrap.json" || nugetBase == "packages.lock.json" || (strings.HasPrefix(nugetBase, "packages.") && strings.HasSuffix(nugetBase, ".lock.json"))
	manifest := lockfiles.IsNuGetLockProject(base)
	sharedInput := strings.EqualFold(base, "Directory.Build.props") || strings.EqualFold(base, "Directory.Build.targets") || strings.EqualFold(base, "Directory.Packages.props")
	relevant := lockCandidate || manifest || sharedInput || lockfiles.IsAlternativeNPMMarker(base)
	// Continue-mode read failures retain the known path. Non-attributable
	// omissions invalidate absence checks for the selected inventory.
	if value.omission != "" && !(a.errorPolicy == "continue" && value.omission == "file_read_error") {
		a.inventoryComplete = false
		a.selectedComplete = false
		a.inventoryOmission = value.omission
	}
	if _, ok := a.selected[value.path]; !ok {
		if len(a.selected) >= lockfiles.DefaultMaxInventoryPaths {
			a.selectedComplete = false
		} else if value.selectedJob == nil {
			a.selected[value.path] = lockfiles.File{Path: value.path, NonRegular: true}
		} else {
			item := *value.selectedJob
			a.selected[value.path] = lockfiles.File{Path: value.path, Size: item.size}
			a.jobs[value.path] = item
		}
	}
	if !relevant {
		return nil
	}
	if len(a.files) >= lockfiles.DefaultMaxInventoryPaths {
		a.inventoryComplete = false
		a.inventoryOmission = "inventory_path_limit"
		return nil
	}
	if _, ok := a.files[value.path]; ok {
		return errors.New("duplicate lockfile path")
	}
	// Keep unreadable and non-regular candidates visible. Only selected regular
	// lockfiles and project manifests retain a reader. Shared inputs and other
	// package managers' files are presence evidence only.
	file := lockfiles.File{Path: value.path, NonRegular: value.selectedJob == nil}
	if value.selectedJob != nil && (lockCandidate || manifest) {
		item := *value.selectedJob
		file.Size = item.size
		a.jobs[value.path] = item
	}
	a.files[value.path] = file
	return nil
}

func (a *lockfileAccumulator) finish(ctx context.Context, root *os.Root, collector *declarations.Collector, report *profile.Report) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !a.inventoryComplete {
		source, tree := "directory", ""
		if report.Declarations != nil {
			source, tree = report.Declarations.Source, report.Declarations.Tree
		}
		reason := a.inventoryOmission
		if reason == "" {
			reason = "inventory_incomplete"
		}
		report.Lockfiles = lockfiles.Skip(source, tree, reason)
		return nil
	}
	if collector == nil || report.Declarations == nil {
		return errors.New("lockfiles require declaration evidence")
	}
	paths := make([]string, 0, len(a.files))
	for name := range a.files {
		paths = append(paths, name)
	}
	slices.Sort(paths)
	inventory := make([]lockfiles.File, 0, len(paths))
	for _, name := range paths {
		inventory = append(inventory, a.files[name])
	}
	selectedPaths := make([]string, 0, len(a.selected))
	for name := range a.selected {
		selectedPaths = append(selectedPaths, name)
	}
	slices.Sort(selectedPaths)
	selectedFiles := make([]lockfiles.File, 0, len(selectedPaths))
	for _, name := range selectedPaths {
		selectedFiles = append(selectedFiles, a.selected[name])
	}
	limits := a.limits
	if a.maxFileBytes > 0 && (limits.FileBytes == 0 && a.maxFileBytes < lockfiles.DefaultMaxFileBytes || limits.FileBytes > 0 && a.maxFileBytes < limits.FileBytes) {
		limits.FileBytes = a.maxFileBytes
	}
	omitted, trees, attributed := collector.OmittedPaths()
	input := lockfiles.Input{
		WorkspaceLocks: a.workspaceLocks,
		Source:         report.Declarations.Source, Tree: report.Declarations.Tree,
		Inventory: inventory, InventoryComplete: true,
		SelectedFiles: selectedFiles, SelectedFilesComplete: a.selectedComplete,
		Declarations: *report.Declarations, ProjectRecords: collector.ProjectRecords(),
		DeclarationOmissions: omitted, DeclarationOmittedTrees: trees, DeclarationOmissionsAttributed: attributed,
		ErrorPolicy: a.errorPolicy,
		ReadSelected: func(ctx context.Context, name string, limit int64) ([]byte, int64, error) {
			selected, ok := a.jobs[name]
			if !ok {
				return nil, 0, errors.New("lockfile is not a selected regular file")
			}
			return selectedSourceAvailabilityRead(root, selected)(ctx, limit)
		},
	}
	var err error
	report.Lockfiles, err = lockfiles.Analyze(ctx, input, limits)
	if err != nil {
		return fmt.Errorf("analyze lockfiles: %w", err)
	}
	return nil
}
