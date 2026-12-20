package registries

import (
	"bytes"
	"context"
	"errors"
	"math"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

type Collector struct {
	report          Report
	pending         map[string][]Candidate
	sources         []Candidate
	sourceTruncated bool
	finished        bool
	// errorPolicy controls per-file read handling at Finish time. "continue"
	// records a per-configuration "file_read_error" omission and keeps the
	// remaining candidates; anything else fails hard, preserving the
	// default trust boundary and never returning a partial report on I/O.
	errorPolicy string
	readErrors  []string
}

// SetErrorPolicy configures how Finish reacts to per-file read failures.
// Pass "continue" to record a per-configuration "file_read_error"
// omission and keep the remaining candidates; the default preserves the
// historical fail-fast contract that never surfaces a caller's original
// I/O error message. Call before Finish.
func (c *Collector) SetErrorPolicy(policy string) { c.errorPolicy = policy }

// ReadErrors returns the paths of registry configurations Finish skipped
// because their bounded read failed under the continue policy. The
// scanner uses this to emit same-shaped "file_read_error" warnings at
// the top level.
func (c *Collector) ReadErrors() []string { return c.readErrors }

func New(source Source, opts Options) (*Collector, error) {
	if opts.MaxFileBytes < 0 || source.Mode != "git" && source.Mode != "directory" {
		return nil, ErrOptions
	}
	if source.Mode == "git" {
		if len(source.Tree) != 40 || strings.Trim(source.Tree, "0123456789abcdef") != "" {
			return nil, ErrOptions
		}
		source.Consistency = "selected_git_tree"
	} else {
		if source.Tree != "" {
			return nil, ErrOptions
		}
		source.Consistency = "live_directory"
	}
	limit := MaxFileBytes
	if opts.MaxFileBytes > 0 {
		limit = min(limit, opts.MaxFileBytes)
	}
	return &Collector{
		pending: map[string][]Candidate{},
		report: Report{
			Status: "complete", Engine: "dircue-registry-declarations", RuleVersion: RuleVersion, Source: source,
			Scope: Scope{
				SupportedConfigurations:         supportedConfigurations(),
				Population:                      "selected_regular_files_including_vendor_and_data",
				Evaluation:                      "declarations_only_no_effective_source_set",
				IdentifierDisclosure:            "qualified_identifiers_and_origins_may_reveal_internal_names_not_secret_detection",
				MaxConfigurationsPerEcosystem:   MaxConfigurationsPerEcosystem,
				MaxFileBytes:                    limit,
				MaxDeclarationsPerConfiguration: MaxDeclarationsPerConfiguration,
				MaxDeclarationsPerEcosystem:     MaxDeclarationsPerEcosystem,
			},
			Coverage:       Coverage{EnumerationComplete: true},
			Configurations: []Configuration{}, Omissions: map[string]int64{},
		},
	}, nil
}

// Add must be called once per selected file by the embedding scanner. Only
// admitted candidates retain callbacks; no file content is retained here.
func (c *Collector) Add(file Candidate) error {
	if c.finished {
		return ErrState
	}
	eco, ok := MatchPath(file.Path)
	if !ok {
		return nil
	}
	if c.report.Coverage.CandidateFiles == math.MaxInt64 {
		return ErrOptions
	}
	c.report.Coverage.CandidateFiles++
	if !safePath(file.Path) {
		return c.Omit("unsupported_path", 1)
	}
	if file.Size < 0 || file.Read == nil {
		return ErrCandidate
	}
	files := c.pending[eco]
	i, exists := slices.BinarySearchFunc(files, file.Path, func(a Candidate, p string) int { return strings.Compare(a.Path, p) })
	if exists {
		return ErrCandidate
	}
	if len(files) == MaxConfigurationsPerEcosystem {
		if err := c.Omit("configuration_limit", 1); err != nil {
			return err
		}
		if i == len(files) {
			return nil
		}
		files[len(files)-1] = Candidate{}
		files = files[:len(files)-1]
	}
	c.pending[eco] = slices.Insert(files, i, file)
	return nil
}

// AddSource retains a bounded, deterministic selected-file inventory for pip
// includes. Callbacks are invoked only after a supported requirements file names
// a confined literal target.
func (c *Collector) AddSource(file Candidate) error {
	if c.finished {
		return ErrState
	}
	if !safePath(file.Path) {
		return nil
	}
	if file.Size < 0 || file.Read == nil {
		return ErrCandidate
	}
	const maxSources = 4096
	i, exists := slices.BinarySearchFunc(c.sources, file.Path, func(a Candidate, p string) int { return strings.Compare(a.Path, p) })
	if exists {
		return nil
	}
	if len(c.sources) == maxSources {
		c.sourceTruncated = true
		if i == len(c.sources) {
			return nil
		}
		c.sources[len(c.sources)-1] = Candidate{}
		c.sources = c.sources[:len(c.sources)-1]
	}
	c.sources = slices.Insert(c.sources, i, file)
	return nil
}

// Omit accepts only fixed reason codes. Tree-size omissions do not imply that
// the number of unvisited configuration files is known.
func (c *Collector) Omit(reason string, count int64) error {
	if c.finished {
		return ErrState
	}
	if count < 1 {
		return ErrOptions
	}
	switch reason {
	case "tree_size_limit", "non_regular_file", "unsupported_path", "file_size_limit", "incomplete_content", "configuration_limit":
	default:
		return ErrOptions
	}
	if count > math.MaxInt64-c.report.Omissions[reason] {
		return ErrOptions
	}
	c.report.Status = "partial"
	c.report.Omissions[reason] += count
	if reason == "tree_size_limit" {
		c.report.Coverage.EnumerationComplete = false
	}
	return nil
}

// Finish consumes the selected callbacks once. Read failures return a fixed
// error, without returning a partial report or exposing the callback's message.
func (c *Collector) Finish(ctx context.Context) (*Report, error) {
	if c.finished {
		return nil, ErrState
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.finished = true
	defer func() { clear(c.pending); c.pending = nil; clear(c.sources); c.sources = nil }()
	var files []Candidate
	for _, group := range c.pending {
		files = append(files, group...)
	}
	slices.SortFunc(files, func(a, b Candidate) int { return strings.Compare(a.Path, b.Path) })
	retained := map[string]int{}
	c.report.Coverage.AdmittedFiles = int64(len(files))
	seen := map[string]string{}
	depth := map[string]int{}
	edges := map[string][]string{}
	for _, file := range files {
		eco, _ := MatchPath(file.Path)
		seen[file.Path] = eco
	}
	included := map[string]bool{}
	includeCount := 0
	for fileIndex := 0; fileIndex < len(files); fileIndex++ {
		file := files[fileIndex]
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		eco := seen[file.Path]
		cfg := configuration(file.Path, eco)
		if file.Size > c.report.Scope.MaxFileBytes {
			cfg.fail("file_size_limit", "not_read")
		} else {
			content, size, err := file.Read(ctx, c.report.Scope.MaxFileBytes+1)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(err, context.Canceled) {
				return nil, context.Canceled
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, context.DeadlineExceeded
			}
			if err != nil {
				if c.errorPolicy == "continue" {
					// Retain per-configuration attribution without exposing the
					// caller's underlying I/O error text through this report.
					cfg.fail("file_read_error", "not_read")
					c.report.Status = "partial"
					c.report.Configurations = append(c.report.Configurations, cfg)
					c.readErrors = append(c.readErrors, file.Path)
					continue
				}
				return nil, ErrRead
			}
			if int64(len(content)) > c.report.Scope.MaxFileBytes+1 {
				return nil, ErrRead
			}
			c.report.Coverage.ReadFiles++
			c.report.Coverage.BytesRead += int64(len(content))
			if size != file.Size || int64(len(content)) != size || int64(len(content)) > c.report.Scope.MaxFileBytes {
				cfg.fail("incomplete_content", "incomplete")
			} else {
				var includes []string
				if included[file.Path] {
					if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
						cfg.fail("unsupported_encoding", "unsupported")
					} else {
						includes = pipRequirements(&cfg, bytes.TrimPrefix(content, []byte{0xef, 0xbb, 0xbf}))
					}
				} else {
					cfg, err = Parse(file.Path, content)
					if err == nil && eco == "python" && path.Base(file.Path) != "pip.conf" && cfg.DeclarationCountComplete {
						scratch := configuration(file.Path, "python")
						includes = pipRequirements(&scratch, bytes.TrimPrefix(content, []byte{0xef, 0xbb, 0xbf}))
					}
				}
				for _, target := range includes {
					includeCount++
					if includeCount > 128 || depth[file.Path] >= 16 {
						cfg.omit("pip_include_limit")
						cfg.DeclarationCountComplete = false
						continue
					}
					edges[file.Path] = append(edges[file.Path], target)
					if targetEco, ok := seen[target]; ok {
						if targetEco != "python" {
							cfg.omit("unsupported_pip_include_target")
						}
						continue
					}
					j, ok := slices.BinarySearchFunc(c.sources, target, func(a Candidate, p string) int { return strings.Compare(a.Path, p) })
					if !ok {
						if c.sourceTruncated {
							cfg.omit("pip_include_inventory_limit")
							cfg.DeclarationCountComplete = false
						} else {
							cfg.omit("pip_include_unavailable")
						}
						continue
					}
					if len(c.pending["python"])+len(included) >= MaxConfigurationsPerEcosystem {
						cfg.omit("pip_include_limit")
						cfg.DeclarationCountComplete = false
						continue
					}
					c.report.Coverage.CandidateFiles++
					seen[target] = "python"
					included[target] = true
					depth[target] = depth[file.Path] + 1
					files = append(files, c.sources[j])
				}
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if err != nil {
					return nil, ErrCandidate
				}
				if cfg.DeclarationCountComplete {
					c.report.Coverage.ParsedFiles++
				}
			}
		}
		c.report.Coverage.ObservedDeclarations += cfg.ObservedDeclarations
		available := MaxDeclarationsPerEcosystem - retained[eco]
		if len(cfg.Declarations) > available {
			omitted := len(cfg.Declarations) - available
			cfg.OmittedDeclarations += int64(omitted)
			cfg.Omissions["ecosystem_declaration_limit"] += int64(omitted)
			cfg.Status = "partial"
			clear(cfg.Declarations[available:])
			cfg.Declarations = cfg.Declarations[:available]
		}
		retained[eco] += len(cfg.Declarations)
		c.report.Coverage.RetainedDeclarations += int64(len(cfg.Declarations))
		if cfg.Status != "complete" {
			c.report.Status = "partial"
		}
		c.report.Configurations = append(c.report.Configurations, cfg)
	}
	c.report.Coverage.AdmittedFiles = int64(len(files))
	// Detect cycles without retaining include text or following an edge twice.
	byPath := map[string]*Configuration{}
	for i := range c.report.Configurations {
		cfg := &c.report.Configurations[i]
		byPath[cfg.Path] = cfg
	}
	colors := map[string]uint8{}
	var visit func(string)
	visit = func(name string) {
		colors[name] = 1
		for _, target := range edges[name] {
			if colors[target] == 1 {
				if cfg := byPath[name]; cfg != nil {
					cfg.omit("pip_include_cycle")
					c.report.Status = "partial"
				}
			} else if colors[target] == 0 {
				visit(target)
			}
		}
		colors[name] = 2
	}
	for _, cfg := range c.report.Configurations {
		if colors[cfg.Path] == 0 {
			visit(cfg.Path)
		}
	}
	slices.SortFunc(c.report.Configurations, func(a, b Configuration) int { return strings.Compare(a.Path, b.Path) })
	for i := range c.report.Configurations {
		cfg := &c.report.Configurations[i]
		if cfg.Ecosystem != "nuget" {
			continue
		}
		for _, other := range c.report.Configurations {
			if other.Ecosystem != "nuget" || other.Path == cfg.Path {
				continue
			}
			parent := path.Dir(other.Path)
			child := path.Dir(cfg.Path)
			if parent == "." && child != "." || strings.HasPrefix(child, parent+"/") {
				cfg.AncestorCandidates = append(cfg.AncestorCandidates, other.Path)
			}
		}
	}
	if !c.report.Coverage.EnumerationComplete && len(files) == 0 {
		c.report.Status = "skipped"
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &c.report, nil
}
