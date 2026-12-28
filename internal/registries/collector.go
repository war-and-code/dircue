package registries

import (
	"container/heap"
	"context"
	"errors"
	"math"
	"path"
	"slices"
	"strings"
)

const maxPipIncludes = 128
const maxAncestorCandidates = 63
const maxTotalAncestorCandidates = 32768

type Collector struct {
	report          Report
	pending         map[string][]Candidate
	sources         sourceHeap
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
	if opts.MaxFileBytes < 0 || opts.MaxConfigurations < 0 || opts.MaxConfigurations > MaxConfigurableConfigurations || source.Mode != "git" && source.Mode != "directory" {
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
	maxConfigs := opts.MaxConfigurations
	if maxConfigs == 0 {
		maxConfigs = MaxConfigurationsPerEcosystem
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
				MaxConfigurationsPerEcosystem:   maxConfigs,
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
	i, exists := slices.BinarySearchFunc(files, file, compareConfigurationCandidate)
	if exists {
		return ErrCandidate
	}
	if len(files) == c.report.Scope.MaxConfigurationsPerEcosystem {
		c.omitConfigurationBudget(eco)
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

func (c *Collector) omitConfigurationBudget(eco string) {
	if c.report.OmissionsByEcosystem == nil {
		c.report.OmissionsByEcosystem = map[string]map[string]int64{}
	}
	if c.report.OmissionsByEcosystem[eco] == nil {
		c.report.OmissionsByEcosystem[eco] = map[string]int64{}
	}
	c.report.OmissionsByEcosystem[eco]["max_configurations_per_ecosystem"]++
}

// Maven settings and shallow POMs carry shared configuration for many modules.
func compareConfigurationCandidate(a, b Candidate) int {
	if path.Base(a.Path) == "settings.xml" || path.Base(a.Path) == "pom.xml" || path.Base(b.Path) == "settings.xml" || path.Base(b.Path) == "pom.xml" {
		priority := func(p string) int {
			if p == "settings.xml" {
				return 0
			}
			if p == "pom.xml" {
				return 1
			}
			if path.Base(p) == "settings.xml" {
				return 2
			}
			return 3
		}
		if d := priority(a.Path) - priority(b.Path); d != 0 {
			return d
		}
		if d := strings.Count(a.Path, "/") - strings.Count(b.Path, "/"); d != 0 {
			return d
		}
	}
	return strings.Compare(a.Path, b.Path)
}

// Pip include inventory supports common requirements extensions and extensionless files.
func PipIncludePath(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case "", ".txt", ".in", ".pip", ".req":
		return true
	}
	return false
}

// Retain a lexical prefix independently of worker arrival order. Delay heap
// construction until overflow, and sort only if an include needs a lookup.
type sourceHeap []Candidate

func (h sourceHeap) Len() int           { return len(h) }
func (h sourceHeap) Less(i, j int) bool { return h[i].Path > h[j].Path }
func (h sourceHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *sourceHeap) Push(v any)        { *h = append(*h, v.(Candidate)) }
func (h *sourceHeap) Pop() any {
	n := len(*h) - 1
	v := (*h)[n]
	(*h)[n] = Candidate{}
	*h = (*h)[:n]
	return v
}

// AddSource is called once per selected regular file. Only a confined
// literal include can trigger an additional read.
func (c *Collector) AddSource(file Candidate) error {
	if c.finished {
		return ErrState
	}
	if !safePath(file.Path) || !PipIncludePath(file.Path) {
		return nil
	}
	if file.Size < 0 || file.Read == nil {
		return ErrCandidate
	}
	const maxSources = 4096
	if len(c.sources) < maxSources {
		c.sources = append(c.sources, file)
		return nil
	}
	if !c.sourceTruncated {
		heap.Init(&c.sources)
		c.sourceTruncated = true
	}
	if file.Path < c.sources[0].Path {
		c.sources[0] = file
		heap.Fix(&c.sources, 0)
	}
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
	included := 0
	sourcesSorted := false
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
				includes := parseConfiguration(&cfg, content)
				for _, target := range includes {
					includeCount++
					if includeCount > maxPipIncludes || depth[file.Path] >= 16 {
						cfg.omit("pip_include_limit")
						cfg.DeclarationCountComplete = false
						continue
					}
					edges[file.Path] = append(edges[file.Path], target)
					if !PipIncludePath(target) {
						cfg.omit("unsupported_pip_include_target")
						cfg.DeclarationCountComplete = false
						continue
					}
					if targetEco, known := MatchPath(target); known && (targetEco != "python" || path.Base(target) == "pip.conf") {
						cfg.omit("unsupported_pip_include_target")
						cfg.DeclarationCountComplete = false
						continue
					}
					if _, ok := seen[target]; ok {
						continue
					}
					if !sourcesSorted {
						slices.SortFunc(c.sources, func(a, b Candidate) int { return strings.Compare(a.Path, b.Path) })
						sourcesSorted = true
					}
					j, ok := slices.BinarySearchFunc(c.sources, target, func(a Candidate, p string) int { return strings.Compare(a.Path, p) })
					if !ok {
						if c.sourceTruncated {
							cfg.omit("pip_include_inventory_limit")
							cfg.DeclarationCountComplete = false
						} else {
							cfg.omit("pip_include_unavailable")
							cfg.DeclarationCountComplete = false
						}
						continue
					}
					if len(c.pending["python"])+included >= c.report.Scope.MaxConfigurationsPerEcosystem {
						c.omitConfigurationBudget("python")
						cfg.omit("pip_include_limit")
						cfg.DeclarationCountComplete = false
						continue
					}
					c.report.Coverage.CandidateFiles++
					seen[target] = "python"
					included++
					depth[target] = depth[file.Path] + 1
					files = append(files, c.sources[j])
				}
				if ctx.Err() != nil {
					return nil, ctx.Err()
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
					cfg.DeclarationCountComplete = false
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
	// An included file with incomplete declarations also leaves its includer
	// incomplete, including every member of a cycle and its consumers.
	for changed := true; changed; {
		changed = false
		for source, targets := range edges {
			cfg := byPath[source]
			if cfg == nil || !cfg.DeclarationCountComplete {
				continue
			}
			for _, target := range targets {
				if child := byPath[target]; child != nil && !child.DeclarationCountComplete {
					cfg.omit("pip_include_incomplete")
					cfg.DeclarationCountComplete = false
					c.report.Status = "partial"
					changed = true
					break
				}
			}
		}
	}
	slices.SortFunc(c.report.Configurations, func(a, b Configuration) int { return strings.Compare(a.Path, b.Path) })
	byDir := map[string][]string{}
	for _, cfg := range c.report.Configurations {
		if cfg.Ecosystem == "nuget" {
			byDir[path.Dir(cfg.Path)] = append(byDir[path.Dir(cfg.Path)], cfg.Path)
		}
	}
	totalAncestors := 0
	for i := range c.report.Configurations {
		cfg := &c.report.Configurations[i]
		if cfg.DeclarationCountComplete {
			c.report.Coverage.ParsedFiles++
		}
		if cfg.Ecosystem != "nuget" {
			continue
		}
		limit := min(maxAncestorCandidates, maxTotalAncestorCandidates-totalAncestors)
		count := 0
		for dir := path.Dir(cfg.Path); dir != "."; {
			dir = path.Dir(dir)
			for _, candidate := range byDir[dir] {
				count++
				pos, _ := slices.BinarySearch(cfg.AncestorCandidates, candidate)
				if pos < limit {
					cfg.AncestorCandidates = slices.Insert(cfg.AncestorCandidates, pos, candidate)
					if len(cfg.AncestorCandidates) > limit {
						cfg.AncestorCandidates = cfg.AncestorCandidates[:limit]
					}
				}
			}
		}
		totalAncestors += len(cfg.AncestorCandidates)
		if count > len(cfg.AncestorCandidates) {
			cfg.Omissions["ancestor_candidates_limit"] += int64(count - len(cfg.AncestorCandidates))
			cfg.Status = "partial"
			c.report.Status = "partial"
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
