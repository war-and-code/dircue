package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/v2/internal/deployables"
	"github.com/war-and-code/dircue/v2/internal/detectors"
	"github.com/war-and-code/dircue/v2/internal/forest"
	"github.com/war-and-code/dircue/v2/internal/intentmap"
	"github.com/war-and-code/dircue/v2/internal/mainframe"
	"github.com/war-and-code/dircue/v2/internal/mapbuild"
	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/scanner"
	"github.com/war-and-code/dircue/v2/internal/treehash"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// ForestDocument is the top-level forest output document.
type ForestDocument struct {
	Archives         []forest.Archive          `json:"archives,omitempty"`
	Opaque           []forest.OpaqueBundle     `json:"opaque_bundles,omitempty"`
	SchemaVersion    string                    `json:"schema_version"`
	Kind             string                    `json:"kind"`
	Status           mapdoc.CoverageStatus     `json:"status"`
	Source           ForestSource              `json:"source"`
	Coverage         []mapdoc.QuestionCoverage `json:"coverage"`
	Roots            []ForestRoot              `json:"roots"`
	EnvironmentTrees []ForestEnvTree           `json:"environment_trees,omitempty"`
	Residual         *mapdoc.Document          `json:"residual"`
	// ResidualTotals counts every regular file in the residual scan exactly once,
	// sourced directly from the scanner's inventory summary (not from map nodes).
	ResidualTotals *ResidualTotals `json:"residual_totals,omitempty"`
}

// ResidualTotals holds a canonical file and byte count for the residual scan.
// Each regular file is counted exactly once regardless of its content role.
type ResidualTotals struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

// ForestSource describes the input to a forest scan.
type ForestSource struct {
	Mode   string         `json:"mode"`
	Path   string         `json:"path"`
	Digest *mapdoc.Digest `json:"digest,omitempty"`
}

// ForestRoot holds the identity and map for one discovered root.
type ForestRoot struct {
	Dirty                *forest.DirtySummary `json:"dirty,omitempty"`
	Path                 string               `json:"path"`
	Kind                 string               `json:"kind"`
	HEAD                 string               `json:"head"`
	Commit               string               `json:"commit,omitempty"`
	Tree                 string               `json:"tree,omitempty"`
	CommitterTime        int64                `json:"committer_time,omitempty"`
	Remotes              []forest.Remote      `json:"remotes"`
	SubmoduleOf          string               `json:"submodule_of,omitempty"`
	IdentityStatus       string               `json:"identity_status"`
	IdentityReason       string               `json:"identity_reason,omitempty"`
	MapStatus            string               `json:"map_status,omitempty"` // "ok" or "failed"
	MapReason            string               `json:"map_reason,omitempty"` // stable reason when failed
	WorkingTreeFiles     int64                `json:"working_tree_files,omitempty"`
	WorkingTreeOnlyFiles *int64               `json:"working_tree_only_files,omitempty"` // regular files absent from the committed tree
	SymlinkFiles         int64                `json:"symlink_files,omitempty"`
	SpecialFiles         int64                `json:"special_files,omitempty"`
	Map                  *mapdoc.Document     `json:"map,omitempty"`
}

// ForestEnvTree summarizes a recognized environment or build-output tree.
type ForestEnvTree struct {
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	Ecosystem  string `json:"ecosystem"`
	Marker     string `json:"marker"`
	Basis      string `json:"basis"`
	Entries    int64  `json:"entries"`
	Bytes      int64  `json:"bytes"`
	Bounded    bool   `json:"bounded"`
	LowerBound bool   `json:"lower_bound,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// runForest implements `dircue map --forest PATH`.
func runForest(ctx context.Context, cmd *cobra.Command, inputPath string, summary bool, opts *options, settings resolvedMapSettings, extended bool) error {
	abs, err := filepath.Abs(inputPath)
	if err != nil {
		return fmt.Errorf("forest: resolve path: %w", err)
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return fmt.Errorf("--forest requires a directory")
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return fmt.Errorf("forest: open root: %w", err)
	}
	defer root.Close()

	// Phase 1: discover roots and env trees.
	discoverOpts := forest.DiscoverOptions{
		Context:        ctx,
		RootCap:        1000,
		Extended:       extended,
		IncludeRemotes: true,
		SummarizeTrees: settings.SummarizeTrees,
		EnvTreeCap:     1_000_000,
	}
	discResult := forest.DiscoverRoots(root, discoverOpts)
	if err := ctx.Err(); err != nil {
		return err
	}
	// After an incomplete walk, undiscovered bundles and roots must not
	// silently re-enter the residual population or optional content reads.
	omitted := discResult.Partial && discResult.PartialReason != "opaque_bundle_incomplete"

	// Build a set of excluded paths (roots and env tree roots) for residual scan.
	excludedPaths := map[string]bool{}
	if extended {
		excludedPaths[".hg"] = true
		excludedPaths[".svn"] = true
	}
	for _, r := range discResult.Roots {
		excludedPaths[r.Path] = true
	}
	for _, et := range discResult.EnvTrees {
		excludedPaths[et.Path] = true
	}
	for _, opaque := range discResult.Opaque {
		excludedPaths[opaque.Path] = true
	}

	// Phase 2: build per-root maps.
	forestRoots := make([]ForestRoot, 0, len(discResult.Roots))
	worktreeCountsPartial := false
	for _, r := range discResult.Roots {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Classify remotes: convert local filesystem paths to root-relative or redact.
		rootWorkdir := filepath.Join(abs, r.Path)
		classifiedRemotes := make([]forest.Remote, len(r.Remotes))
		for i, rem := range r.Remotes {
			classifiedRemotes[i] = forest.ClassifyRemote(rem, abs, rootWorkdir)
		}

		fr := ForestRoot{
			Path:           r.Path,
			Kind:           string(r.Kind),
			HEAD:           r.HEAD,
			Commit:         r.Commit,
			Tree:           r.Tree,
			CommitterTime:  r.CommitterTime,
			Remotes:        classifiedRemotes,
			SubmoduleOf:    r.SubmoduleOf,
			IdentityStatus: string(r.IdentityStatus),
			IdentityReason: r.IdentityReason,
		}

		// Build a Git-mode map for every resolved root, including bare repos.
		var head *forest.HeadEntries
		if r.IdentityStatus == forest.IdentityResolved {
			res := buildRootMap(ctx, abs, rootWorkdir, r.Tree, settings)
			head = res.Head
			if res.Status == "ok" {
				fr.MapStatus = "ok"
				fr.Map = res.Map
			} else {
				fr.MapStatus = "failed"
				fr.MapReason = res.Reason
			}
		}

		// Report regular files even when the committed tree is unavailable.
		if !omitted && (r.Kind == forest.RootGitWorktree || r.Kind == forest.RootGitSubmodule) {
			wtCounts := forest.CountWorkingTreeFiles(ctx, root, r.Path, excludedPaths, head)
			worktreeCountsPartial = worktreeCountsPartial || wtCounts.Partial
			fr.WorkingTreeFiles = wtCounts.Regular
			if !wtCounts.Partial {
				fr.WorkingTreeOnlyFiles = &wtCounts.WorkingOnly
			}
			fr.SymlinkFiles = wtCounts.Symlinks
			fr.SpecialFiles = wtCounts.Special
			if extended {
				dirty := forest.DirtyWorktree(ctx, root, r.Path, forest.DirtyOptions{Head: head, Excluded: excludedPaths, MaxFiles: settings.MaxFiles, MaxFileBytes: settings.MaxFileBytes})
				fr.Dirty = &dirty
			}
		}
		forestRoots = append(forestRoots, fr)
	}

	// Phase 3: residual map (directory mode, excluding roots and env trees).
	residualDoc := mapdoc.New()
	var residualTotals *ResidualTotals
	if omitted {
		for _, question := range []string{"components", "content", mapdoc.QuestionSourceBinding} {
			residualDoc.Coverage = append(residualDoc.Coverage, mapdoc.QuestionCoverage{
				Question: question, Scope: ".", Coverage: mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: []string{"discovery_incomplete"}},
			})
		}
	} else {
		residualDoc, residualTotals, err = buildResidualMap(ctx, abs, excludedPaths, discResult.EnvTrees, scanner.ErrorPolicy(opts.onError), settings)
		if err != nil {
			return err
		}
	}
	applyMapSettings(&residualDoc, settings)

	// Build env tree list for output and derive environment_trees coverage.
	envTreesCovStatus := mapdoc.CoverageComplete
	envTreesCovReasons := []string{}
	envTrees := make([]ForestEnvTree, 0, len(discResult.EnvTrees))
	for _, et := range discResult.EnvTrees {
		envTrees = append(envTrees, ForestEnvTree{
			Path:       et.Path,
			Kind:       string(et.Kind),
			Ecosystem:  et.Ecosystem,
			Marker:     et.Marker,
			Basis:      et.Basis,
			Entries:    et.Entries,
			Bytes:      et.Bytes,
			Bounded:    et.Bounded,
			LowerBound: et.LowerBound,
			Reason:     et.Reason,
		})
		if et.LowerBound {
			envTreesCovStatus = mapdoc.CoveragePartial
			if et.Reason != "" && !containsString(envTreesCovReasons, et.Reason) {
				envTreesCovReasons = append(envTreesCovReasons, et.Reason)
			}
		}
	}
	if envTreesCovStatus == mapdoc.CoveragePartial && len(envTreesCovReasons) == 0 {
		envTreesCovReasons = []string{"entry_cap_reached"}
	}

	var archives []forest.Archive
	archivesPartial := omitted
	if extended && !omitted {
		archiveExcluded := map[string]bool{}
		for _, r := range discResult.Roots {
			if r.Kind == forest.RootGitBare {
				archiveExcluded[r.Path] = true
			}
		}
		for _, et := range discResult.EnvTrees {
			archiveExcluded[et.Path] = true
		}
		for _, o := range discResult.Opaque {
			archiveExcluded[o.Path] = true
		}
		archives, archivesPartial = forest.CollectArchives(ctx, root, archiveExcluded)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	// Assemble forest document.
	forestStatus := mapdoc.CoverageComplete
	if archivesPartial {
		forestStatus = mapdoc.CoveragePartial
	}
	rootsStatus := mapdoc.CoverageComplete
	rootsReasons := []string{}

	if worktreeCountsPartial {
		rootsStatus = mapdoc.CoveragePartial
		rootsReasons = append(rootsReasons, "worktree_counts_incomplete")
	}
	if omitted {
		envTreesCovStatus = mapdoc.CoveragePartial
		envTreesCovReasons = append(envTreesCovReasons, "discovery_incomplete")
	}
	if discResult.Partial {
		forestStatus = mapdoc.CoveragePartial
		rootsStatus = mapdoc.CoveragePartial
		rootsReasons = append(rootsReasons, discResult.PartialReason)
	}
	for _, r := range forestRoots {
		if r.IdentityStatus == string(forest.IdentityUnknown) {
			forestStatus = mapdoc.CoveragePartial
			rootsStatus = mapdoc.CoveragePartial
			if !containsString(rootsReasons, "identity_unknown") {
				rootsReasons = append(rootsReasons, "identity_unknown")
			}
		}
		if r.MapStatus == "failed" {
			forestStatus = mapdoc.CoveragePartial
			rootsStatus = mapdoc.CoveragePartial
			if !containsString(rootsReasons, "map_build_failed") {
				rootsReasons = append(rootsReasons, "map_build_failed")
			}
		}
		if r.WorkingTreeOnlyFiles != nil && *r.WorkingTreeOnlyFiles > 0 {
			rootsStatus = mapdoc.CoveragePartial
			if !containsString(rootsReasons, "working_tree_only_files") {
				rootsReasons = append(rootsReasons, "working_tree_only_files")
			}
		}
	}

	// The input root's content identity covers everything under it, with
	// nested repositories recorded as gitlinks at their checked-out commits.
	var sourceDigest *mapdoc.Digest
	var sourceBinding *mapdoc.Coverage
	if omitted {
		sourceBinding = &mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: []string{"discovery_incomplete"}}
	} else if extended && len(discResult.Opaque) > 0 && settings.DigestScope != "off" {
		sourceBinding = &mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: []string{"opaque_bundles_excluded_from_digest"}}
	} else {
		sourceDigest, sourceBinding, err = mapbuild.DirectoryDigest(ctx, abs, settings.DigestScope, treehash.Options{Format: treehash.Format(settings.DigestFormat), MaxEntries: settings.MaxFiles, MaxBytes: settings.DigestBytes, Workers: settings.Workers})
		if err != nil {
			return err
		}
	}
	residualCoverage := mapdoc.Coverage{Status: residualDoc.Status, Reasons: []string{}}
	if omitted {
		residualCoverage = mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: []string{"discovery_incomplete"}}
	} else if residualCoverage.Status != mapdoc.CoverageComplete {
		residualCoverage.Reasons = []string{"residual_map_not_complete_see_residual_coverage"}
	}
	doc := ForestDocument{
		SchemaVersion: "1.0.0",
		Kind:          "forest",
		Status:        forestStatus,
		// Paths are portable: the input root is always ".".
		Source: ForestSource{Mode: "directory", Path: ".", Digest: sourceDigest},
		Coverage: []mapdoc.QuestionCoverage{
			{Question: mapdoc.QuestionSourceBinding, Scope: ".", Coverage: *sourceBinding},
			{Question: "roots", Scope: ".", Coverage: mapdoc.Coverage{
				Status:  rootsStatus,
				Reasons: rootsReasons,
			}},
			{Question: "residual", Scope: ".", Coverage: residualCoverage},
			{Question: "environment_trees", Scope: ".", Coverage: mapdoc.Coverage{Status: envTreesCovStatus, Reasons: envTreesCovReasons}},
		},
		Archives:         archives,
		Opaque:           discResult.Opaque,
		Roots:            forestRoots,
		EnvironmentTrees: envTrees,
		Residual:         &residualDoc,
		ResidualTotals:   residualTotals,
	}

	if extended {
		for _, r := range forestRoots {
			if r.Dirty != nil {
				doc.Status = mapdoc.CoveragePartial
				doc.Coverage = append(doc.Coverage, mapdoc.QuestionCoverage{Question: "working_tree", Scope: r.Path, Coverage: mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: r.Dirty.Reasons}})
			}
		}
		status := mapdoc.CoverageComplete
		reasons := []string{}
		if archivesPartial {
			status = mapdoc.CoveragePartial
			reasons = append(reasons, "archive_inspection_incomplete")
		}
		doc.Coverage = append(doc.Coverage, mapdoc.QuestionCoverage{Question: "archives", Scope: ".", Coverage: mapdoc.Coverage{Status: status, Reasons: reasons}})
		status = mapdoc.CoverageComplete
		reasons = []string{}
		if omitted || discResult.PartialReason == "opaque_bundle_incomplete" {
			status = mapdoc.CoveragePartial
			reasons = append(reasons, discResult.PartialReason)
		}
		doc.Coverage = append(doc.Coverage, mapdoc.QuestionCoverage{Question: "opaque_bundles", Scope: ".", Coverage: mapdoc.Coverage{Status: status, Reasons: reasons}})
	}
	// As with a map document, the forest status is the weakest question
	// status, so a complete forest never hides a partial answer.
	for _, q := range doc.Coverage {
		switch {
		case q.Status == mapdoc.CoverageUnknown && doc.Status == mapdoc.CoverageComplete:
			doc.Status = mapdoc.CoveragePartial
		case q.Status == mapdoc.CoveragePartial && doc.Status == mapdoc.CoverageComplete:
			doc.Status = mapdoc.CoveragePartial
		}
	}
	if summary || !opts.json && terminalOutput(cmd.OutOrStdout()) {
		return writeForestSummary(cmd.OutOrStdout(), doc)
	}

	data, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("marshal forest: %w", err)
	}
	data = append(data, '\n')
	n, err := cmd.OutOrStdout().Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func buildResidualMap(ctx context.Context, abs string, excludedPaths map[string]bool, trees []forest.EnvTreeSummary, policy scanner.ErrorPolicy, settings resolvedMapSettings) (mapdoc.Document, *ResidualTotals, error) {
	mf := mainframe.New()
	deployObserver := deployables.NewCollector(deployables.Options{})
	intentObserver := intentmap.New(intentmap.Options{MaxObservations: settings.IntentObservations})
	residualReport, err := scanner.Scan(ctx, abs, scanner.Options{
		Source:                    "directory",
		ErrorPolicy:               policy,
		Workers:                   settings.Workers,
		MaxTreeSize:               settings.MaxFiles,
		MaxFileBytes:              settings.MaxFileBytes,
		GitObjectCacheBytes:       settings.GitCacheBytes,
		GitSharedReadBytes:        settings.GitSharedReadBytes,
		SummarizeTrees:            false, // env trees already discovered in phase 1
		ExcludePaths:              excludedPaths,
		Detectors:                 append(detectors.Default(), deployObserver, intentObserver, mf),
		PortablePaths:             true,
		Discovery:                 true,
		Declarations:              true,
		Registries:                settings.RegistryLimitExplicit,
		RegistryMaxConfigurations: settings.RegistryMaxConfigurations,
		DeclarationMaxDocuments:   settings.DeclarationMaxDocuments,
		DeclarationMaxInputBytes:  settings.DeclarationMaxInputBytes,
		Formats:                   true,
	})
	if err != nil {
		return mapdoc.Document{}, nil, fmt.Errorf("forest residual scan: %w", err)
	}
	// Add env tree summaries to residual report for coverage accounting.
	for _, et := range trees {
		residualReport.SummarizedTrees = append(residualReport.SummarizedTrees, profile.SummarizedTree{
			Path: et.Path, Kind: string(et.Kind), Ecosystem: et.Ecosystem,
			Marker: et.Marker, Basis: et.Basis,
			Entries: et.Entries, Bytes: et.Bytes, Bounded: et.Bounded,
			LowerBound: et.LowerBound, Reason: et.Reason,
		})
	}

	if residualReport.Declarations != nil {
		intentObserver.AddDeclarations(residualReport.Declarations.Projects)
	}
	residualIntent, err := intentObserver.Finish(ctx)
	if err != nil {
		return mapdoc.Document{}, nil, err
	}
	residualDoc, err := mapbuild.Build(residualReport, mapbuild.Options{
		Deployables: deployObserver.Finish(), Mainframe: mf,
		Intent: residualIntent,
	})
	if err != nil {
		return mapdoc.Document{}, nil, fmt.Errorf("forest residual map: %w", err)
	}

	// The inventory counts each file once. A skipped scan has no totals,
	// even though its zero-value inventory looks like an empty directory.
	if residualReport.Discovery.Status == "skipped" {
		return residualDoc, nil, nil
	}
	inv := residualReport.Discovery.Inventory
	return residualDoc, &ResidualTotals{Files: inv.Files, Bytes: inv.Bytes}, nil
}

// rootMapResult holds the outcome of a single-root map build.
type rootMapResult struct {
	Map    *mapdoc.Document
	Status string // "ok" or "failed"
	Reason string // stable reason string when Status == "failed"
	Head   *forest.HeadEntries
}

// buildRootMap runs a Git-mode map on a single discovered root.
// It always uses Source: "git" to ensure committed-tree scanning regardless of
// whether the root is a bare repo or a working tree.
func buildRootMap(ctx context.Context, boundary, rootPath, tree string, settings resolvedMapSettings) rootMapResult {
	mf := mainframe.New()
	deployObserver := deployables.NewCollector(deployables.Options{})
	intentObserver := intentmap.New(intentmap.Options{MaxObservations: settings.IntentObservations})
	hooks := append(detectors.Default(), deployObserver, intentObserver, mf)
	head := &forest.HeadEntries{}
	report, err := scanner.Scan(ctx, rootPath, scanner.Options{
		Tree:                      tree,
		GitEntry:                  head.Add,
		GitBoundary:               boundary,
		Source:                    "git",
		ErrorPolicy:               scanner.ErrorPolicyContinue,
		Workers:                   settings.Workers,
		MaxTreeSize:               settings.MaxFiles,
		MaxFileBytes:              settings.MaxFileBytes,
		GitObjectCacheBytes:       settings.GitCacheBytes,
		GitSharedReadBytes:        settings.GitSharedReadBytes,
		Detectors:                 hooks,
		PortablePaths:             true,
		Discovery:                 true,
		Declarations:              true,
		DeclarationMaxDocuments:   settings.DeclarationMaxDocuments,
		DeclarationMaxInputBytes:  settings.DeclarationMaxInputBytes,
		Formats:                   true,
		Availability:              true,
		Environments:              true,
		Registries:                true,
		RegistryMaxConfigurations: settings.RegistryMaxConfigurations,
	})
	if err != nil {
		return rootMapResult{Status: "failed", Reason: classifyMapError(err)}
	}
	if report.Declarations != nil {
		intentObserver.AddDeclarations(report.Declarations.Projects)
	}
	intentReport, err := intentObserver.Finish(ctx)
	if err != nil {
		return rootMapResult{Status: "failed", Reason: "intent_finish_error"}
	}
	doc, err := mapbuild.Build(report, mapbuild.Options{
		Deployables: deployObserver.Finish(), Mainframe: mf,
		Intent: intentReport,
	})
	if err != nil {
		return rootMapResult{Status: "failed", Reason: "mapbuild_error"}
	}
	applyMapSettings(&doc, settings)
	for _, warning := range report.Warnings {
		if warning.Code == "tree_size_limit" {
			head = nil
			break
		}
	}
	return rootMapResult{Map: &doc, Status: "ok", Head: head}
}

// classifyMapError returns a stable, path-free reason string for a map build error.
func classifyMapError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "no git repository"):
		return "no_git_repository"
	case strings.Contains(msg, "HEAD"):
		return "head_unresolvable"
	case strings.Contains(msg, "tree size"):
		return "tree_size_limit"
	case strings.Contains(msg, "timeout") || strings.Contains(msg, "context"):
		return "timeout"
	default:
		return "scan_error"
	}
}

// writeForestSummary writes a one-screen human-readable summary of a forest.
func writeForestSummary(out io.Writer, doc ForestDocument) error {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	line("Forest: %s (%d roots, %d environment trees)", doc.Status, len(doc.Roots), len(doc.EnvironmentTrees))
	line("")

	if len(doc.Roots) > 0 {
		line("Roots:")
		line("  %-30s %-14s %-9s %-9s %-12s %-5s %-5s %s",
			"Path", "Kind", "Branch", "Commit", "Date", "Comp", "Lang", "Top languages / Remote host")
		for _, r := range doc.Roots {
			branch := truncate(strings.TrimPrefix(r.HEAD, "refs/heads/"), 9)
			shortCommit := r.Commit
			if len(shortCommit) > 8 {
				shortCommit = shortCommit[:8]
			}
			dateStr := ""
			if r.CommitterTime > 0 {
				dateStr = time.Unix(r.CommitterTime, 0).UTC().Format("2006-01-02")
			}
			remoteHost := ""
			for _, rem := range r.Remotes {
				if rem.Name == "origin" || remoteHost == "" {
					remoteHost = diagnosticValue(extractRemoteLabel(rem))
				}
			}

			// Extract top 3 languages and component count from the root map.
			compCount, langCount := 0, 0
			var topLangs []string
			if r.Map != nil {
				type langEntry struct {
					name  string
					bytes int64
				}
				var langs []langEntry
				for _, n := range r.Map.Nodes {
					if n.Kind == mapdoc.NodeContent && n.Properties["role"] == "language_population" {
						if langName := n.Properties["language"]; langName != "" {
							b, _ := strconv.ParseInt(n.Properties["bytes"], 10, 64)
							langs = append(langs, langEntry{langName, b})
						}
					}
					if n.Kind == mapdoc.NodeComponent {
						compCount++
					}
				}
				langCount = len(langs)
				sort.SliceStable(langs, func(i, j int) bool { return langs[i].bytes > langs[j].bytes })
				for i, l := range langs {
					if i >= 3 {
						break
					}
					topLangs = append(topLangs, l.name)
				}
			}
			langStr := strings.Join(topLangs, ", ")
			if langStr == "" {
				langStr = remoteHost
			} else if remoteHost != "" {
				langStr = langStr + " · " + remoteHost
			}

			line("  %-30s %-14s %-9s %-9s %-12s %-5d %-5d %s",
				truncate(r.Path, 30), r.Kind, branch, shortCommit, dateStr,
				compCount, langCount, langStr)
			if d := r.Dirty; d != nil {
				if slices.Contains(d.Reasons, "commondir_invalid") || slices.Contains(d.Reasons, "index_parse_failed") || slices.Contains(d.Reasons, "index_unreadable_or_limit") || slices.Contains(d.Reasons, "worktree_unreadable") && d.Staged == nil {
					line("    Working tree unknown (%s)", strings.Join(d.Reasons, ", "))
				} else {
					line("    Working tree (partial)  %d modified, %d deleted, %d untracked", d.Modified, d.Deleted, d.Untracked)
					if stage := d.Staged; stage != nil {
						line("    Staged  %d added, %d modified, %d deleted", stage.Added, stage.Modified, stage.Deleted)
					} else {
						line("    Staged changes unknown")
					}
				}
			}
		}
		line("")
	}

	if len(doc.Archives) > 0 {
		members, partial := 0, 0
		var logical int64
		for _, a := range doc.Archives {
			members += len(a.Members)
			if a.Status != "complete" {
				partial++
			}
			for _, m := range a.Members {
				logical += m.Size
			}
		}
		line("Archives: %d observed, %d partial, %d members, %s logical member bytes", len(doc.Archives), partial, members, formatBytes(logical))
		line("")
	}
	if len(doc.Opaque) > 0 {
		line("Opaque bundles: %d observed", len(doc.Opaque))
		for _, o := range doc.Opaque[:min(10, len(doc.Opaque))] {
			line("  %-30s %-24s %s (%s)", truncate(o.Path, 30), o.Description, formatBytes(o.Bytes), o.Status)
		}
		line("")
	}

	if len(doc.EnvironmentTrees) > 0 {
		// Group by kind+ecosystem.
		type ecosystemKey struct{ kind, ecosystem string }
		type ecosystemStats struct {
			count   int
			entries int64
			bytes   int64
			partial bool
		}
		grouped := map[ecosystemKey]*ecosystemStats{}
		var order []ecosystemKey
		for _, et := range doc.EnvironmentTrees {
			k := ecosystemKey{et.Kind, et.Ecosystem}
			if _, ok := grouped[k]; !ok {
				order = append(order, k)
				grouped[k] = &ecosystemStats{}
			}
			s := grouped[k]
			s.count++
			s.entries += et.Entries
			if et.Bytes > math.MaxInt64-s.bytes {
				s.partial = true
			} else {
				s.bytes += et.Bytes
			}
			s.partial = s.partial || et.LowerBound
		}
		sort.Slice(order, func(i, j int) bool {
			if order[i].kind != order[j].kind {
				return order[i].kind < order[j].kind
			}
			return order[i].ecosystem < order[j].ecosystem
		})
		line("Environment trees:")
		for _, k := range order {
			s := grouped[k]
			suffix := ""
			if s.partial {
				suffix = " (partial)"
			}
			line("  %-20s %-20s  %d tree(s), %s entries, %s%s",
				k.kind, k.ecosystem, s.count,
				formatCount(s.entries), formatBytes(s.bytes), suffix)
		}
		line("")
	}

	// Residual totals from the canonical inventory (each file counted once).
	if doc.ResidualTotals != nil {
		line("Residual (unrooted): %s files, %s",
			formatCount(doc.ResidualTotals.Files), formatBytes(doc.ResidualTotals.Bytes))
		line("")
	} else {
		line("Residual (unrooted): unknown")
		line("")
	}

	// Unknowns.
	var unknowns []string
	for _, r := range doc.Roots {
		if r.IdentityStatus == string(forest.IdentityUnknown) {
			unknowns = append(unknowns, diagnosticValue(r.Path)+" ("+r.IdentityReason+")")
		}
	}
	if len(unknowns) > 0 {
		line("Unknowns:")
		for _, u := range unknowns {
			line("  %s", u)
		}
	}

	_, err := io.WriteString(out, b.String())
	return err
}

// extractRemoteLabel returns a short display label for a remote (host or "local").
func extractRemoteLabel(rem forest.Remote) string {
	if rem.Kind == "local_path" {
		return "local"
	}
	if rem.URL == nil {
		return ""
	}
	u := *rem.URL
	// For scp-like: host:path
	if !strings.Contains(u, "://") {
		if colon := strings.IndexByte(u, ':'); colon >= 0 {
			return u[:colon]
		}
		return u
	}
	// For URL scheme://host/...
	if idx := strings.Index(u, "://"); idx >= 0 {
		rest := u[idx+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			return rest[:slash]
		}
		return rest
	}
	return u
}

// containsString reports whether s is in slice.
func containsString(slice []string, s string) bool {
	for _, v := range slice {
		if v == s {
			return true
		}
	}
	return false
}

func truncate(s string, n int) string {
	s = terminalValue(s)
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n-1]) + "…"
}

func formatCount(n int64) string {
	if n < 1000 {
		return strconv.FormatInt(n, 10)
	}
	if n < 1_000_000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
}

func formatBytes(b int64) string {
	switch {
	case b < 1024:
		return strconv.FormatInt(b, 10) + " B"
	case b < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(b)/1024)
	case b < 1024*1024*1024:
		return fmt.Sprintf("%.1f MiB", float64(b)/1024/1024)
	default:
		return fmt.Sprintf("%.1f GiB", float64(b)/1024/1024/1024)
	}
}
