// Package dircuemap builds evidence-backed directory maps in process.
package dircuemap

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/deployables"
	"github.com/war-and-code/dircue/v2/internal/detectors"
	"github.com/war-and-code/dircue/v2/internal/factcache"
	"github.com/war-and-code/dircue/v2/internal/intentmap"
	"github.com/war-and-code/dircue/v2/internal/mainframe"
	"github.com/war-and-code/dircue/v2/internal/mapbuild"
	"github.com/war-and-code/dircue/v2/internal/maphooks"
	"github.com/war-and-code/dircue/v2/internal/registries"
	"github.com/war-and-code/dircue/v2/internal/resolution"
	"github.com/war-and-code/dircue/v2/internal/scanner"
	"github.com/war-and-code/dircue/v2/internal/treehash"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// Options controls source selection and resource bounds. Start with
// DefaultOptions to match the CLI's balanced settings. A zero Options value
// also selects those defaults. Source is auto, git, or directory; ErrorPolicy
// is fail or continue. DigestScope is git, raw, or off. A zero DigestBytes
// uses the default 16 GiB limit. Set it to -1 to remove the limit.
// DisableTreeSummary opts out of directory tree summarization.
// ResolutionWork bounds traversal when ResolutionUnits is enabled.
// Zero selects the default traversal budget. ResolutionMaxFiles and
// ResolutionMaxBytes bound selected non-Maven adapter files and retained manifest
// bytes per adapter family; ResolutionLockfileBytes bounds each lockfile.
// Zero selects the default for each bound.
// NamespacePatterns is a list of up to 64 package namespace
// expressions (for example maven:org.example.*). It implies ResolutionUnits.
type Options struct {
	// CacheDir enables the optional local language fact cache. Empty disables it.
	CacheDir                            string
	RegistryMaxConfigurations           int
	DeclarationMaxDocuments             int
	DeclarationMaxInputBytes            int64
	Source, Revision, Tree, ErrorPolicy string
	Workers, MaxFiles                   int
	MaxFileBytes, GitCacheBytes         int64
	// GitSharedReadBytes bounds complete Git blobs reused between observers.
	// Zero selects the balanced default. Set -1 to disable reuse.
	GitSharedReadBytes                          int64
	DigestScope, DigestFormat                   string
	DigestBytes                                 int64
	DisableTreeSummary                          bool
	IntentObservations                          int
	ResolutionUnits                             bool
	ResolutionWork, ResolutionMaxFiles          int
	ResolutionMaxBytes, ResolutionLockfileBytes int64
	NamespacePatterns                           []string
}

// DefaultOptions returns settings equivalent to the CLI's balanced preset.
func DefaultOptions() Options {
	return Options{
		Source: "auto", ErrorPolicy: "fail", MaxFiles: scanner.DefaultMaxTreeSize,
		GitCacheBytes: 96 << 20, GitSharedReadBytes: 4 << 20, DigestScope: "git", DigestFormat: "sha1", DigestBytes: 16 << 30,
		ResolutionWork: resolution.DefaultWork, ResolutionMaxFiles: resolution.DefaultAdapterFiles,
		ResolutionMaxBytes: resolution.DefaultAdapterBytes, ResolutionLockfileBytes: resolution.DefaultLockfileBytes,
	}
}

// Build scans path and returns a normalized, validated map. It honors context
// cancellation; errors wrap underlying scan or filesystem errors where possible.
// No inspected content is executed. Provider attachments are a CLI-only feature.
func Build(ctx context.Context, path string, opts Options) (mapdoc.Document, error) {
	return build(ctx, path, opts, nil, nil)
}

func build(ctx context.Context, path string, opts Options, scope *scopeScan, request *snapshotRequest) (mapdoc.Document, error) {
	if err := ctx.Err(); err != nil {
		return mapdoc.Document{}, err
	}
	if path == "" {
		return mapdoc.Document{}, fmt.Errorf("map requires a directory")
	}
	defaults := DefaultOptions()
	if len(opts.NamespacePatterns) > 0 {
		opts.ResolutionUnits = true
	}
	rules, err := resolution.ParseNamespaces(opts.NamespacePatterns)
	if err != nil {
		return mapdoc.Document{}, err
	}
	if opts.Source == "" {
		opts.Source = defaults.Source
	}
	if opts.ErrorPolicy == "" {
		opts.ErrorPolicy = defaults.ErrorPolicy
	}
	if opts.MaxFiles == 0 {
		opts.MaxFiles = defaults.MaxFiles
	}
	switch {
	case opts.GitSharedReadBytes == 0:
		opts.GitSharedReadBytes = defaults.GitSharedReadBytes
	case opts.GitSharedReadBytes == -1:
		opts.GitSharedReadBytes = 0
	case opts.GitSharedReadBytes < 0 || opts.GitSharedReadBytes > 64<<20:
		return mapdoc.Document{}, fmt.Errorf("GitSharedReadBytes must be -1 or between 0 and 64 MiB")
	}
	if opts.GitCacheBytes == 0 {
		opts.GitCacheBytes = defaults.GitCacheBytes
	}
	if opts.ResolutionWork == 0 {
		opts.ResolutionWork = defaults.ResolutionWork
	}
	if opts.ResolutionMaxFiles == 0 {
		opts.ResolutionMaxFiles = defaults.ResolutionMaxFiles
	}
	if opts.ResolutionMaxBytes == 0 {
		opts.ResolutionMaxBytes = defaults.ResolutionMaxBytes
	}
	if opts.ResolutionLockfileBytes == 0 {
		opts.ResolutionLockfileBytes = defaults.ResolutionLockfileBytes
	}
	if opts.DigestScope == "" {
		opts.DigestScope = defaults.DigestScope
	}
	if opts.DigestBytes == 0 {
		opts.DigestBytes = defaults.DigestBytes
	}
	if opts.DigestFormat == "" {
		opts.DigestFormat = defaults.DigestFormat
	}
	if opts.Source == "auto" && (opts.Revision != "" || opts.Tree != "") {
		opts.Source = "git"
	}
	switch {
	case opts.DeclarationMaxDocuments < 0 || opts.DeclarationMaxDocuments > declarations.MaxConfigurableDocuments || opts.DeclarationMaxInputBytes < 0 || opts.DeclarationMaxInputBytes > declarations.MaxConfigurableInputBytes:
		return mapdoc.Document{}, fmt.Errorf("invalid declaration ecosystem budget")
	case opts.RegistryMaxConfigurations < 0 || opts.RegistryMaxConfigurations > registries.MaxConfigurableConfigurations:
		return mapdoc.Document{}, fmt.Errorf("RegistryMaxConfigurations must be between 0 and %d", registries.MaxConfigurableConfigurations)
	case opts.Workers < 0 || opts.Workers > 1024:
		return mapdoc.Document{}, fmt.Errorf("Workers must be between 0 and 1024")
	case opts.MaxFiles < 1 || opts.MaxFiles > 10_000_000:
		return mapdoc.Document{}, fmt.Errorf("MaxFiles must be between 1 and 10000000")
	case opts.GitCacheBytes < 1<<20 || opts.GitCacheBytes > 2<<30:
		return mapdoc.Document{}, fmt.Errorf("GitCacheBytes must be between 1 MiB and 2 GiB")
	case opts.DigestBytes < -1 || opts.DigestBytes > 0 && opts.DigestBytes < 1<<20:
		return mapdoc.Document{}, fmt.Errorf("DigestBytes must be -1, zero, or at least 1 MiB")
	case opts.MaxFileBytes < 0 || opts.MaxFileBytes == math.MaxInt64:
		return mapdoc.Document{}, fmt.Errorf("MaxFileBytes must be between 0 and %d", int64(math.MaxInt64-1))
	case opts.Source != "auto" && opts.Source != "git" && opts.Source != "directory":
		return mapdoc.Document{}, fmt.Errorf("unknown source %q", opts.Source)
	case opts.ErrorPolicy != "fail" && opts.ErrorPolicy != "continue":
		return mapdoc.Document{}, fmt.Errorf("unknown error policy %q", opts.ErrorPolicy)
	case opts.Revision != "" && opts.Tree != "":
		return mapdoc.Document{}, fmt.Errorf("revision and tree are mutually exclusive")
	case strings.Contains(opts.Revision, ":"):
		return mapdoc.Document{}, fmt.Errorf("revision must select a commit, not a rev:path expression")
	case opts.Source == "directory" && (opts.Revision != "" || opts.Tree != ""):
		return mapdoc.Document{}, fmt.Errorf("revision and tree require Git source")
	case opts.IntentObservations < 0 || opts.IntentObservations > intentmap.MaxObservations:
		return mapdoc.Document{}, fmt.Errorf("IntentObservations must be between 0 and %d", intentmap.MaxObservations)
	case opts.ResolutionMaxFiles < 1 || opts.ResolutionMaxFiles > resolution.MaxAdapterFiles:
		return mapdoc.Document{}, fmt.Errorf("ResolutionMaxFiles must be between 0 and %d", resolution.MaxAdapterFiles)
	case opts.ResolutionMaxBytes < 1 || opts.ResolutionMaxBytes > resolution.MaxAdapterBytes:
		return mapdoc.Document{}, fmt.Errorf("ResolutionMaxBytes must be between 0 and %d", resolution.MaxAdapterBytes)
	case opts.ResolutionLockfileBytes < 1 || opts.ResolutionLockfileBytes > resolution.MaxLockfileBytes:
		return mapdoc.Document{}, fmt.Errorf("ResolutionLockfileBytes must be between 0 and %d", resolution.MaxLockfileBytes)
	case opts.ResolutionWork < 1 || opts.ResolutionWork > resolution.MaxWork:
		return mapdoc.Document{}, fmt.Errorf("ResolutionWork must be between 0 and %d", resolution.MaxWork)
	}
	if opts.DigestScope != "git" && opts.DigestScope != "raw" && opts.DigestScope != "off" {
		return mapdoc.Document{}, fmt.Errorf("invalid digest scope %q", opts.DigestScope)
	}
	if opts.DigestFormat != "sha1" && opts.DigestFormat != "sha256" {
		return mapdoc.Document{}, fmt.Errorf("invalid digest format %q", opts.DigestFormat)
	}
	scanOpts := scanner.Options{
		Source: opts.Source, Revision: opts.Revision, Tree: opts.Tree, ErrorPolicy: scanner.ErrorPolicy(opts.ErrorPolicy),
		Workers: opts.Workers, MaxTreeSize: opts.MaxFiles, MaxFileBytes: opts.MaxFileBytes, GitObjectCacheBytes: opts.GitCacheBytes, GitSharedReadBytes: opts.GitSharedReadBytes,
		SummarizeTrees: !opts.DisableTreeSummary, PortablePaths: true, Discovery: true, Declarations: true, ResolutionOnly: scope != nil,
		Registries: true, NamespaceRules: rules, RegistryMaxConfigurations: opts.RegistryMaxConfigurations, DeclarationMaxDocuments: opts.DeclarationMaxDocuments, DeclarationMaxInputBytes: opts.DeclarationMaxInputBytes, ResolutionUnits: opts.ResolutionUnits, ResolutionWork: opts.ResolutionWork, ResolutionMaxFiles: opts.ResolutionMaxFiles, ResolutionMaxBytes: opts.ResolutionMaxBytes, ResolutionLockfileBytes: opts.ResolutionLockfileBytes,
	}
	if request != nil {
		if err := request.configure(&scanOpts); err != nil {
			return mapdoc.Document{}, err
		}
	}
	cacheDir, err := ValidateCacheDir(path, opts.CacheDir)
	if err != nil {
		return mapdoc.Document{}, err
	}
	if st, err := os.Stat(path); err != nil {
		return mapdoc.Document{}, err
	} else if !st.IsDir() {
		return mapdoc.Document{}, fmt.Errorf("map requires a directory")
	}
	digestBytes := opts.DigestBytes
	if digestBytes == -1 {
		digestBytes = 0
	}
	var digest *mapdoc.Digest
	var binding *mapdoc.Coverage
	var digestErr error
	computeDigest := func(ctx context.Context) {
		digest, binding, digestErr = mapbuild.DirectoryDigest(ctx, path, opts.DigestScope, treehash.Options{
			Format: treehash.Format(opts.DigestFormat), MaxEntries: opts.MaxFiles, MaxBytes: digestBytes, Workers: opts.Workers,
		})
	}
	var walk sync.WaitGroup
	parallel := opts.DigestScope != "off" && (opts.Source == "directory" || opts.Source == "auto" && !hasRootDotGit(path))
	if parallel {
		digestCtx, cancel := context.WithCancel(ctx)
		walk.Go(func() { computeDigest(digestCtx) })
		// A failed scan must also stop and join its concurrent directory walk.
		defer func() {
			cancel()
			walk.Wait()
		}()
	}
	var deploy *deployables.Collector
	var intent *intentmap.Detector
	var mainframeCollector *mainframe.Collector
	if scope != nil {
		scope.observeEntries(&scanOpts)
	} else {
		deploy = deployables.NewCollector(deployables.Options{})
		intent = intentmap.New(intentmap.Options{MaxObservations: opts.IntentObservations})
		mainframeCollector = mainframe.New()
		scanOpts.Detectors = append(detectors.Default(), deploy, intent, mainframeCollector)
		scanOpts.Formats, scanOpts.Availability, scanOpts.Environments = true, true, true
	}
	var store *factcache.Store
	instrumentation := maphooks.From(ctx)
	if instrumentation != nil {
		store = instrumentation.FactCache
		scanOpts.RunCounters = instrumentation.Counters
		if instrumentation.CountLines && scope == nil {
			scanOpts.Metrics = &scanner.MetricsOptions{}
		}
		scanOpts.GitReadMetrics = instrumentation.GitMetrics
	}
	scanOpts.FactCache = store.ForDir(cacheDir)
	report, err := scanner.Scan(ctx, path, scanOpts)
	if err != nil {
		return mapdoc.Document{}, err
	}
	if request != nil {
		request.report.Profile = report
	}
	if instrumentation != nil && instrumentation.AfterScan != nil {
		if hookErr := instrumentation.AfterScan(report); hookErr != nil {
			return mapdoc.Document{}, hookErr
		}
	}
	buildOpts := mapbuild.Options{Revision: opts.Revision, Commit: report.Discovery.Source.Commit, ResolutionOnly: scope != nil}
	if opts.Tree != "" {
		buildOpts.Revision = "tree:" + opts.Tree
	}
	if scope != nil {
		if err := scope.qualify(report); err != nil {
			return mapdoc.Document{}, err
		}
		return mapbuild.Build(report, buildOpts)
	}
	if report.Declarations != nil {
		intent.AddDeclarations(report.Declarations.Projects)
	}
	intentReport, err := intent.Finish(ctx)
	if err != nil {
		return mapdoc.Document{}, err
	}
	buildOpts.Deployables, buildOpts.Intent, buildOpts.Mainframe = deploy.Finish(), intentReport, mainframeCollector
	if report.Discovery.Source.Mode == "directory" {
		if parallel {
			walk.Wait()
		} else {
			computeDigest(ctx)
		}
		if digestErr != nil {
			return mapdoc.Document{}, digestErr
		}
		// A separate walk can observe different bytes in a live directory,
		// even when every selected file retains its size. The digest describes
		// that walk alone and cannot establish atomic cross-section identity.
		if request != nil && digest != nil {
			binding.Status = mapdoc.CoveragePartial
			binding.Reasons = append(binding.Reasons, "live_directory_not_atomic")
		}
		buildOpts.SourceDigest, buildOpts.SourceBinding = digest, binding
	}
	if err := ctx.Err(); err != nil {
		return mapdoc.Document{}, err
	}
	return mapbuild.Build(report, buildOpts)
}

func hasRootDotGit(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}
