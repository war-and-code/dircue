// Package dircuemap builds evidence-backed directory maps in process.
package dircuemap

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/war-and-code/dircue/internal/deployables"
	"github.com/war-and-code/dircue/internal/detectors"
	"github.com/war-and-code/dircue/internal/intentmap"
	"github.com/war-and-code/dircue/internal/mapbuild"
	"github.com/war-and-code/dircue/internal/maphooks"
	"github.com/war-and-code/dircue/internal/resolution"
	"github.com/war-and-code/dircue/internal/scanner"
	"github.com/war-and-code/dircue/internal/treehash"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

// Options controls source selection and resource bounds. Start with
// DefaultOptions to match the CLI's balanced settings. A zero Options value
// also selects those defaults. Source is auto, git, or directory; ErrorPolicy
// is fail or continue. DigestScope is git, raw, or off.
type Options struct {
	Source, Revision, Tree, ErrorPolicy string
	Workers, MaxFiles                   int
	MaxFileBytes, GitCacheBytes         int64
	DigestScope, DigestFormat           string
	DigestBytes                         int64
	SummarizeTrees                      bool
	IntentObservations                  int
	ResolutionUnits                     bool
	NamespacePatterns                   string
}

// DefaultOptions returns settings equivalent to the CLI's balanced preset.
func DefaultOptions() Options {
	return Options{Source: "auto", ErrorPolicy: "fail", MaxFiles: 100000, GitCacheBytes: 96 << 20, DigestScope: "git", DigestFormat: "sha1", DigestBytes: 16 << 30, SummarizeTrees: true}
}

// Build scans path and returns a normalized, validated map. It honors context
// cancellation; errors wrap underlying scan or filesystem errors where possible.
// No inspected content is executed. Provider attachments are a CLI-only feature.
func Build(ctx context.Context, path string, opts Options) (mapdoc.Document, error) {
	if opts == (Options{}) {
		opts = DefaultOptions()
	}
	var patterns []string
	if opts.NamespacePatterns != "" {
		patterns = strings.Split(opts.NamespacePatterns, ",")
		opts.ResolutionUnits = true
	}
	rules, err := resolution.ParseNamespaces(patterns)
	if err != nil {
		return mapdoc.Document{}, err
	}
	if opts.Source == "" {
		opts.Source = "auto"
	}
	if opts.ErrorPolicy == "" {
		opts.ErrorPolicy = "fail"
	}
	if opts.MaxFiles == 0 {
		opts.MaxFiles = 100000
	}
	if opts.DigestScope == "" {
		opts.DigestScope = "git"
	}
	if opts.DigestFormat == "" {
		opts.DigestFormat = "sha1"
	}
	if opts.Source == "auto" && (opts.Revision != "" || opts.Tree != "") {
		opts.Source = "git"
	}
	if opts.MaxFiles < 1 || opts.MaxFiles > 10000000 || opts.Workers < 0 || opts.Workers > 1024 || opts.MaxFileBytes < 0 || opts.GitCacheBytes < 0 || opts.DigestBytes < 0 || opts.IntentObservations < 0 {
		return mapdoc.Document{}, fmt.Errorf("invalid map resource bounds")
	}
	if opts.DigestScope != "git" && opts.DigestScope != "raw" && opts.DigestScope != "off" {
		return mapdoc.Document{}, fmt.Errorf("invalid digest scope %q", opts.DigestScope)
	}
	if opts.DigestFormat != "sha1" && opts.DigestFormat != "sha256" {
		return mapdoc.Document{}, fmt.Errorf("invalid digest format %q", opts.DigestFormat)
	}
	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		return mapdoc.Document{}, fmt.Errorf("map requires a directory")
	}
	digestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var early chan digestOutcome
	if opts.DigestScope != "off" && (opts.Source == "directory" || opts.Source == "auto" && !hasRootDotGit(path)) {
		early = make(chan digestOutcome, 1)
		go func() { d, b, e := directoryDigest(digestCtx, path, opts); early <- digestOutcome{d, b, e} }()
	}
	deploy := deployables.NewCollector(deployables.Options{})
	intent := intentmap.New(intentmap.Options{MaxObservations: opts.IntentObservations})
	hooks := append(detectors.Default(), deploy, intent)
	scanOpts := scanner.Options{Source: opts.Source, Revision: opts.Revision, Tree: opts.Tree, ErrorPolicy: scanner.ErrorPolicy(opts.ErrorPolicy), Workers: opts.Workers, MaxTreeSize: opts.MaxFiles, MaxFileBytes: opts.MaxFileBytes, GitObjectCacheBytes: opts.GitCacheBytes, SummarizeTrees: opts.SummarizeTrees, Detectors: hooks, Discovery: true, Declarations: true, Formats: true, Availability: true, Environments: true, Registries: true, ResolutionUnits: opts.ResolutionUnits}
	instrumentation := maphooks.From(ctx)
	if instrumentation != nil {
		scanOpts.RunCounters = instrumentation.Counters
	}
	report, err := scanner.Scan(ctx, path, scanOpts)
	if instrumentation != nil && instrumentation.AfterScan != nil {
		if hookErr := instrumentation.AfterScan(report); hookErr != nil {
			return mapdoc.Document{}, hookErr
		}
	}
	if err != nil {
		return mapdoc.Document{}, err
	}
	if report.Declarations != nil {
		intent.AddDeclarations(report.Declarations.Projects)
	}
	intentReport, err := intent.Finish(ctx)
	if err != nil {
		return mapdoc.Document{}, err
	}
	revision := opts.Revision
	if opts.Tree != "" {
		revision = "tree:" + opts.Tree
	}
	buildOpts := mapbuild.Options{Revision: revision, Commit: report.Discovery.Source.Commit, Deployables: deploy.Finish(), Intent: intentReport}
	if report.Discovery.Source.Mode == "directory" {
		var outcome digestOutcome
		if early != nil {
			outcome = <-early
		} else {
			outcome.digest, outcome.binding, outcome.err = directoryDigest(ctx, path, opts)
		}
		if outcome.err != nil {
			return mapdoc.Document{}, outcome.err
		}
		buildOpts.SourceDigest, buildOpts.SourceBinding = outcome.digest, outcome.binding
	}
	rules.Apply(report.ResolutionUnits, report.Declarations)
	doc, err := mapbuild.Build(report, buildOpts)
	if err != nil {
		return mapdoc.Document{}, err
	}
	return mapdoc.Normalize(doc)
}

type digestOutcome struct {
	digest  *mapdoc.Digest
	binding *mapdoc.Coverage
	err     error
}

func hasRootDotGit(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}
func directoryDigest(ctx context.Context, dir string, opts Options) (*mapdoc.Digest, *mapdoc.Coverage, error) {
	if opts.DigestScope == "off" {
		return nil, &mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: []string{"source_digest_disabled"}}, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, &mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: []string{treehash.ReasonUnreadableEntry}}, nil
	}
	defer root.Close()
	scope := treehash.ScopeGit
	if opts.DigestScope == "raw" {
		scope = treehash.ScopeRaw
	}
	result, err := treehash.Compute(ctx, root, treehash.Options{Format: treehash.Format(opts.DigestFormat), Scope: scope, MaxEntries: opts.MaxFiles, MaxBytes: opts.DigestBytes, Workers: opts.Workers})
	if err != nil {
		return nil, nil, err
	}
	if result.Status == treehash.StatusUnavailable {
		return nil, &mapdoc.Coverage{Status: mapdoc.CoverageUnknown, Reasons: result.Reasons}, nil
	}
	d := &mapdoc.Digest{Algorithm: result.Algorithm, Scope: result.Scope.ScopeFilter(), Normalization: result.Scope.Normalization(), Value: result.TreeID}
	if result.Status == treehash.StatusPartial {
		return d, &mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: result.Reasons}, nil
	}
	return d, &mapdoc.Coverage{Status: mapdoc.CoverageComplete, Reasons: []string{}}, nil
}
