package declarations

import (
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/jsonorder"
	"github.com/war-and-code/dircue/v2/internal/projects"
)

const MaxInventoryPaths = 200000
const MaxInputBytes int64 = 64 << 20
const MaxConfigurableInputBytes int64 = 256 << 20
const MaxConfigurableDocuments = 16384
const MaxOutputBytes = 16 << 20
const MaxDiagnostics = 1024

// MaxOmittedPaths bounds the internal record of omitted manifests and
// unreadable directories. Beyond it, omissions remain counted but are no longer
// attributable to a path.
const MaxOmittedPaths = 4096

// Candidate reads only the already selected source snapshot.
type Candidate struct {
	Path   string
	Size   int64
	Read   func(context.Context, int64) ([]byte, int64, error)
	Legacy *projects.Document
}

type candidates []Candidate

func (h candidates) Len() int           { return len(h) }
func (h candidates) Less(i, j int) bool { return h[i].Path > h[j].Path }
func (h candidates) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *candidates) Push(v any)        { *h = append(*h, v.(Candidate)) }
func (h *candidates) Pop() any          { v := (*h)[len(*h)-1]; *h = (*h)[:len(*h)-1]; return v }

type Collector struct {
	report                 Report
	files                  map[string]bool
	fileSizes              map[string]int64
	paths                  candidates
	groupPaths             map[string]*candidates
	groupDocuments         int
	groupInputBytes        int64
	inventory              candidates
	readLimit              int64
	finished               bool
	finishErr              error
	retainPythonInputFacts bool
	pythonInputFacts       map[string]PythonInputFacts
	pythonInputFactsBytes  int
	retainRecords          bool
	records                []ProjectRecord
	// errorPolicy controls per-file read handling at Finish time. "continue"
	// records a per-path "file-read-error" diagnostic and marks the manifest
	// omitted; anything else fails hard, preserving the default trust
	// boundary.
	errorPolicy string
	readErrors  []string
	// omittedPaths and omittedTrees attribute omissions for internal consumers
	// that only need to know whether a manifest could have been omitted. They
	// are never serialized. Unattributed omissions are counted separately.
	omittedPaths        []string
	omittedTrees        []string
	unattributedOmitted int64
	// interpreted lists manifests read in full that parsed into a document or
	// held no declarations, including documents later merged into another
	// project record.
	interpreted []string
}

// EnablePythonInputFacts requests compact, bounded facts before inventory resolution.
func (c *Collector) EnablePythonInputFacts() { c.retainPythonInputFacts = true }

// PythonInputFacts returns facts for successfully read pyprojects.
func (c *Collector) PythonInputFacts() map[string]PythonInputFacts { return c.pythonInputFacts }

// SetErrorPolicy configures how Finish reacts to per-manifest read failures.
// Pass "continue" to record a per-path "file-read-error" diagnostic and
// keep the remaining candidates; the default preserves the historical
// fail-fast contract. Call before Finish.
func (c *Collector) SetErrorPolicy(policy string) { c.errorPolicy = policy }

// ReadErrors returns the paths of selected manifests Finish skipped because
// their bounded read failed under the continue policy. The scanner uses
// this to emit same-shaped "file_read_error" warnings at the top level.
func (c *Collector) ReadErrors() []string { return c.readErrors }

func New(source, tree string, maxFileBytes int64) *Collector {
	limit := MaxManifestBytes
	if maxFileBytes > 0 {
		limit = min(limit, maxFileBytes)
	}
	return &Collector{report: Report{Provider: "dircue", ProviderVersion: ProviderVersion, Status: "complete", SupportedEcosystems: []string{
		"autoconf", "bazel-module", "bazel-workspace", "cargo", "clojure-deps", "clojure-leiningen", "cmake",
		"dart-pub", "deno", "dotnet", "elixir-mix", "erlang-rebar", "go", "gradle", "haskell-cabal", "haskell-stack",
		"julia-project", "kbuild-kconfig", "maven", "meson", "native-build", "npm", "perl-cpanfile", "perl-extutils",
		"php-composer", "python", "python-uv", "r-package", "ruby-bundler", "ruby-gem",
		"scala-sbt", "swift-package", "zig-build",
	}, Selection: "selected-regular-files-excluding-node-modules", Source: source, Tree: tree, Limits: Limits{ManifestBytes: limit, Documents: MaxDocuments, ObservationsPerManifest: MaxObservationsPerManifest, TotalObservations: MaxTotalObservations, StringBytes: MaxStringBytes, Patterns: MaxPatterns, InventoryPaths: MaxInventoryPaths, InputBytes: MaxInputBytes, OutputBytes: MaxOutputBytes, ResolutionWork: map[string]int{"npm": 1 << 20, "python-uv": pythonMatchBudget, "cargo": cargoMaxResolutionWork}}, Projects: []Project{}, Diagnostics: []Diagnostic{}}, files: map[string]bool{}, readLimit: limit}
}

// SetEcosystemBudgets enables independent lexical candidate and byte pools.
// Zero values use historical per-pool defaults. Call before adding candidates.
func (c *Collector) SetEcosystemBudgets(documents int, inputBytes int64) error {
	if documents < 0 || documents > MaxConfigurableDocuments || inputBytes < 0 || inputBytes > MaxConfigurableInputBytes || c.finished || c.groupPaths != nil || c.report.Coverage.SelectedFiles > 0 {
		return errors.New("invalid declaration ecosystem budgets")
	}
	if documents == 0 {
		documents = MaxDocuments
	}
	if inputBytes == 0 {
		inputBytes = MaxInputBytes
	}
	c.report.EcosystemBudgets = true
	c.groupPaths = map[string]*candidates{}
	c.groupDocuments = documents
	c.groupInputBytes = inputBytes
	c.report.Limits.Documents = documents
	c.report.Limits.InputBytes = inputBytes
	return nil
}
func (c *Collector) budgetOmit(eco, budget string) {
	if c.report.BudgetOmissions == nil {
		c.report.BudgetOmissions = map[string]map[string]int64{}
	}
	if c.report.BudgetOmissions[eco] == nil {
		c.report.BudgetOmissions[eco] = map[string]int64{}
	}
	c.report.BudgetOmissions[eco][budget]++
}

// InstalledNPM reports whether a path belongs to an excluded dependency tree.
func InstalledNPM(name string) bool { return strings.Contains("/"+name+"/", "/node_modules/") }

// IsManifest excludes installed npm contents even when language analysis includes them.
func IsManifest(name string) bool {
	if InstalledNPM(name) {
		return false
	}
	base := path.Base(name)
	switch base {
	case "package.json", "go.mod", "go.work", "Cargo.toml", "pyproject.toml", "setup.py", "setup.cfg", "Pipfile", "Kbuild", "Kconfig":
		return true
	// Ruby
	case "Gemfile":
		return true
	case "application.rb":
		// Only the conventional Rails config/application.rb carries an app name.
		lower := strings.ToLower(strings.ReplaceAll(name, "\\", "/"))
		return lower == "config/application.rb" || strings.HasSuffix(lower, "/config/application.rb")

	// PHP
	case "composer.json":
		return true
	// Swift
	case "Package.swift":
		return true
	// Dart/Flutter
	case "pubspec.yaml":
		return true
	// Elixir
	case "mix.exs":
		return true
	// Erlang
	case "rebar.config":
		return true
	// Scala
	case "build.sbt":
		return true
	// Haskell
	case "stack.yaml":
		return true
	// CMake
	case "CMakeLists.txt", "meson.build", "configure.ac", "Makefile", "GNUmakefile", "makefile", "Makefile.am", "BUILD", "BUILD.bazel", "BUCK", "BUCK.v2":
		return true
	// Deno
	case "deno.json", "deno.jsonc":
		return true
	// Bazel (root-level only — checked by the scanner before calling IsManifest)
	case "MODULE.bazel", "WORKSPACE":
		return true
	// Zig
	case "build.zig":
		return true
	// Julia
	case "Project.toml":
		return true
	// R
	case "DESCRIPTION":
		return true
	// Clojure
	case "deps.edn", "project.clj":
		return true
	// Perl
	case "cpanfile", "Makefile.PL":
		return true
	}
	if strings.HasPrefix(base, "requirements") && strings.HasSuffix(base, ".txt") {
		return true
	}
	// Any .txt file directly inside a requirements/ directory (e.g. requirements/prod.txt).
	// Bounded to one directory level; these are include targets, not standalone components.
	if strings.HasSuffix(base, ".txt") && path.Base(path.Dir(name)) == "requirements" {
		return true
	}
	if strings.HasSuffix(base, ".gemspec") {
		return true
	}
	if strings.HasSuffix(base, ".cabal") {
		return true
	}
	return projects.IsDotnet(name) || projects.IsJVM(name)
}

func (c *Collector) diagnostic(code, message string) {
	c.report.Status = "partial"
	for _, d := range c.report.Diagnostics {
		if d.Code == code && d.Path == "." {
			return
		}
	}
	c.report.Diagnostics = append(c.report.Diagnostics, Diagnostic{Path: ".", Code: code, Message: message})
}

// Omit records an omission whose selected path is not known.
func (c *Collector) Omit() {
	c.report.Coverage.OmittedFiles++
	c.unattributedOmitted++
}

// OmitPath records an omission of one known selected file. Only a manifest
// name is retained: any other omitted file cannot hide a declaration.
func (c *Collector) OmitPath(name string) {
	c.report.Coverage.OmittedFiles++
	if IsManifest(name) {
		c.attribute(&c.omittedPaths, name)
	}
}

// OmitTree records a selected directory that could not be read, which can hide
// a manifest at any depth below it unless it is inside installed npm contents.
func (c *Collector) OmitTree(dir string) {
	c.report.Coverage.OmittedFiles++
	if !InstalledNPM(dir) {
		c.attribute(&c.omittedTrees, dir)
	}
}

func (c *Collector) attribute(list *[]string, name string) {
	if len(c.omittedPaths)+len(c.omittedTrees) >= MaxOmittedPaths {
		c.unattributedOmitted++
		return
	}
	*list = append(*list, name)
}

// OmittedPaths returns the omitted manifest paths, the unreadable directories,
// and whether every other omission is known to be a file that is not a
// manifest. Paths are sorted and may contain text that is not valid UTF-8;
// callers must not serialize them without validation.
func (c *Collector) OmittedPaths() (manifests, trees []string, attributed bool) {
	manifests, trees = slices.Clone(c.omittedPaths), slices.Clone(c.omittedTrees)
	slices.Sort(manifests)
	slices.Sort(trees)
	return manifests, trees, c.unattributedOmitted == 0
}

// InterpretedPaths returns selected manifests that were read in full and
// either parsed into a declaration document or held no declarations, such as a
// pyproject.toml with only tool settings. A parsed document merged into
// another project record, such as requirements.txt beside pyproject.toml, is
// included. Like OmittedPaths, the result is never serialized.
func (c *Collector) InterpretedPaths() []string {
	out := slices.Clone(c.interpreted)
	slices.Sort(out)
	return out
}

// RecordSelectedFileSize retains bounded metadata for local artifact lookup.
// It does not open the target or rely on the sparse discovery candidate list.
func (c *Collector) RecordSelectedFileSize(name string, size int64) {
	ext := strings.ToLower(path.Ext(name))
	if (ext != ".jar" && ext != ".dll") || size < 0 || !c.files[name] {
		return
	}
	if c.fileSizes == nil {
		c.fileSizes = map[string]int64{}
	}
	c.fileSizes[name] = size
}
func (c *Collector) Skip(reason string) *Report {
	c.report.Status = "skipped"
	c.report.Diagnostics = append(c.report.Diagnostics, Diagnostic{Path: ".", Code: reason, Message: "The selected inventory was not analyzed."})
	return &c.report
}

func (c *Collector) Add(name string, candidate *Candidate) {
	c.report.Coverage.SelectedFiles++
	if !utf8.ValidString(name) || (candidate != nil && !utf8.ValidString(candidate.Path)) {
		c.OmitPath(name)
		c.diagnostic("invalid-path-text", "A selected filename cannot be represented faithfully as UTF-8.")
		if candidate != nil {
			c.report.Coverage.ManifestCandidates++
		}
		return
	}
	// Once inventory coverage is capped no absence is a definite missing target.
	if c.files[name] {
		return
	}
	if len(c.files) < MaxInventoryPaths && len(name) <= MaxStringBytes {
		c.files[name] = true
		heap.Push(&c.inventory, Candidate{Path: name})
	} else {
		c.diagnostic("inventory-limit", "The declaration inventory path limit was reached.")
		if len(name) <= MaxStringBytes && len(c.inventory) > 0 && name < c.inventory[0].Path {
			c.OmitPath(c.inventory[0].Path)
			delete(c.files, c.inventory[0].Path)
			delete(c.fileSizes, c.inventory[0].Path)
			c.inventory[0] = Candidate{Path: name}
			heap.Fix(&c.inventory, 0)
			c.files[name] = true
		} else {
			c.OmitPath(name)
		}
	}
	if candidate == nil {
		return
	}
	if len(candidate.Path) > MaxStringBytes {
		c.OmitPath(candidate.Path)
		return
	}
	c.report.Coverage.ManifestCandidates++
	pool := &c.paths
	limit := MaxDocuments
	eco := manifestFamily(candidate.Path)
	if c.groupPaths != nil {
		pool = c.groupPaths[eco]
		if pool == nil {
			pool = &candidates{}
			c.groupPaths[eco] = pool
		}
		limit = c.groupDocuments
	}
	if len(*pool) < limit {
		heap.Push(pool, *candidate)
		return
	}
	c.diagnostic("manifest-count-limit", "Only the lexically first supported manifests were retained.")
	if c.groupPaths != nil {
		c.budgetOmit(eco, "documents")
	}
	if candidate.Path < (*pool)[0].Path {
		c.OmitPath((*pool)[0].Path)
		(*pool)[0] = *candidate
		heap.Fix(pool, 0)
	} else {
		c.OmitPath(candidate.Path)
	}

}

func (c *Collector) Finish(ctx context.Context) (report *Report, err error) {
	if c.finished {
		return &c.report, c.finishErr
	}
	c.finished = true
	defer func() { c.finishErr = err }()
	if c.groupPaths != nil {
		for _, pool := range c.groupPaths {
			c.paths = append(c.paths, (*pool)...)
		}
		c.groupPaths = nil
	}
	slices.SortFunc(c.paths, func(a, b Candidate) int { return strings.Compare(a.Path, b.Path) })
	docs := make([]*Document, 0, len(c.paths))
	var bytesRead int64
	groupBytes := map[string]int64{}
	isolated := c.groupDocuments > 0
	for _, candidate := range c.paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		eco := manifestFamily(candidate.Path)
		available := MaxInputBytes - bytesRead
		if isolated {
			available = c.groupInputBytes - groupBytes[eco]
		}
		if candidate.Size > c.readLimit || candidate.Size < 0 || candidate.Size > available {
			if isolated {
				if candidate.Size > c.readLimit {
					c.budgetOmit(eco, "manifest_bytes")
				}
				if candidate.Size > available {
					c.budgetOmit(eco, "input_bytes")
				}
			}
			c.OmitPath(candidate.Path)
			c.diagnostic("manifest-read-limit", "One or more manifests exceeded the per-file or total manifest read limit.")
			continue
		}
		var d *Document
		if candidate.Legacy != nil {
			d = fromLegacy(candidate.Path, *candidate.Legacy)
			bytesRead += candidate.Size
			groupBytes[eco] += candidate.Size
		} else {
			if candidate.Read == nil {
				return nil, errors.New("declaration candidate has no selected-source reader")
			}
			readLimit := c.readLimit + 1
			if isolated {
				readLimit = min(readLimit, available)
			}
			content, size, err := candidate.Read(ctx, readLimit)
			if err != nil {
				if isolated {
					groupBytes[eco] += readLimit
				}
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				// The callback may return a derived cancellation before ctx.Err is
				// visible here. Never turn cancellation into a success-shaped
				// partial declaration report.
				if errors.Is(err, context.Canceled) {
					return nil, context.Canceled
				}
				if errors.Is(err, context.DeadlineExceeded) {
					return nil, context.DeadlineExceeded
				}
				if c.errorPolicy == "continue" {
					// Preserve remaining manifests. The per-path diagnostic
					// keeps the omission attributable and stays disjoint
					// from the module's other incompleteness reasons.
					c.OmitPath(candidate.Path)
					c.report.Status = "partial"
					if len(c.report.Diagnostics) < MaxDiagnostics {
						c.report.Diagnostics = append(c.report.Diagnostics, Diagnostic{Path: candidate.Path, Code: "file-read-error", Message: "A selected manifest could not be read."})
					} else {
						c.report.Coverage.OmittedDiagnostics++
					}
					c.readErrors = append(c.readErrors, candidate.Path)
					continue
				}
				return nil, errors.New("could not read a selected declaration manifest")
			}
			if size != int64(len(content)) || isolated && size != candidate.Size || size > c.readLimit || size > available {
				if isolated {
					groupBytes[eco] += min(int64(len(content)), available)
					if size > c.readLimit || int64(len(content)) > c.readLimit {
						c.budgetOmit(eco, "manifest_bytes")
					}
					if size > available || int64(len(content)) > available {
						c.budgetOmit(eco, "input_bytes")
					}
				}
				c.OmitPath(candidate.Path)
				c.diagnostic("incomplete-manifest", "One or more manifests changed, were incomplete, or exceeded a read limit.")
				continue
			}
			bytesRead += size
			groupBytes[eco] += size
			d = Parse(candidate.Path, content)
		}
		if c.retainPythonInputFacts && path.Base(candidate.Path) == "pyproject.toml" {
			facts := pythonInputFacts(d)
			cost := pythonFactSelectionCost(candidate.Path, facts)
			if cost <= MaxOutputBytes-c.pythonInputFactsBytes {
				if c.pythonInputFacts == nil {
					c.pythonInputFacts = make(map[string]PythonInputFacts)
				}
				c.pythonInputFacts[candidate.Path] = facts
				c.pythonInputFactsBytes += cost
			}
		}
		if d == nil || d.Parsed {
			c.interpreted = append(c.interpreted, candidate.Path)
		}
		if d != nil {
			docs = append(docs, d)
			if d.Parsed {
				c.report.Coverage.ParsedManifests++
			}
		}
	}
	for _, resolve := range []func([]*Document, map[string]bool){ResolveNPM, ResolveGo, ResolvePython, ResolveCargo, ResolveKernelProjects} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resolve(docs, c.files)
	}
	// Python inventory resolution adds local workspace dependency references.
	// Fold those into the same bounded facts used by the resolution adapter.
	if c.retainPythonInputFacts {
		for _, d := range docs {
			if d.Project == nil {
				continue
			}
			name := d.Project.ID
			facts, ok := c.pythonInputFacts[name]
			if !ok {
				continue
			}
			cost := 0
			for _, ref := range d.Project.References {
				if pythonInputReference(ref.Kind) {
					cost += len(ref.Kind) + len(ref.Target) + 192
				}
			}
			if cost > MaxOutputBytes-c.pythonInputFactsBytes {
				delete(c.pythonInputFacts, name)
				continue
			}
			for _, ref := range d.Project.References {
				if pythonInputReference(ref.Kind) {
					facts.References = append(facts.References, Reference{Kind: strings.Clone(ref.Kind), Target: strings.Clone(ref.Target)})
				}
			}
			c.pythonInputFacts[name] = facts
			c.pythonInputFactsBytes += cost
		}
	}
	resolveLegacy(docs, c.files, c.fileSizes)
	resolveGradleNames(docs)
	totalBytes := 0
	for _, d := range docs {
		for _, diagnostic := range d.Diagnostics {
			if len(c.report.Diagnostics) < MaxDiagnostics {
				c.report.Diagnostics = append(c.report.Diagnostics, diagnostic)
			} else {
				c.report.Coverage.OmittedDiagnostics++
				c.report.Status = "partial"
			}
		}
		if d.Project == nil {
			continue
		}
		p := d.Project
		// Canonical ordering is independent of parser maps and scanner workers.
		jsonorder.Sort(p.Requirements)
		jsonorder.Sort(p.References)
		jsonorder.Sort(p.Interfaces)
		n := len(p.Requirements) + len(p.References) + len(p.Interfaces)
		encoded, _ := json.Marshal(p)
		if n > MaxTotalObservations-c.report.Coverage.RetainedObservations || len(encoded) > MaxOutputBytes-totalBytes {
			if isolated {
				eco := manifestFamily(p.ID)
				if n > MaxTotalObservations-c.report.Coverage.RetainedObservations {
					c.budgetOmit(eco, "total_observations")
				}
				if len(encoded) > MaxOutputBytes-totalBytes {
					c.budgetOmit(eco, "output_bytes")
				}
			}
			c.OmitPath(p.ID)
			c.diagnostic("report-limit", "The retained declaration report limit was reached.")
			continue
		}
		totalBytes += len(encoded)
		c.report.Coverage.RetainedObservations += n
		c.report.Projects = append(c.report.Projects, *p)
	}
	if len(c.report.Diagnostics) > 0 || c.report.Coverage.OmittedFiles > 0 {
		c.report.Status = "partial"
	}
	// A diagnostic in one manifest does not change the selected-file inventory
	// and must not turn definite missing references into unresolved ones. Only
	// an inventory omission can make an absent target uncertain.
	if c.report.Coverage.OmittedFiles > 0 {
		for i := range c.report.Projects {
			for j := range c.report.Projects[i].References {
				r := &c.report.Projects[i].References[j]
				if r.TargetStatus == "missing" {
					if r.Kind == "local-artifact" && c.report.Coverage.OmittedFiles > 0 {
						r.TargetStatus = "unknown"
						r.State = "unresolved"
						continue
					}
					r.TargetStatus = "unresolved"
					r.State = "unresolved"
				}
			}
		}
	}
	jsonorder.Sort(c.report.Diagnostics)
	c.boundOutput()
	if c.retainRecords {
		retained := make(map[string]Project, len(c.report.Projects))
		for _, p := range c.report.Projects {
			retained[p.ID] = p
		}
		for _, d := range docs {
			if d.Project == nil {
				continue
			}
			if p, ok := retained[d.Project.ID]; ok {
				record := ProjectRecord{Project: p, Parsed: d.Parsed, Complete: !d.limited, WorkspaceDeclared: d.workspaceDeclared}
				if data, ok := d.Data.(*pythonData); ok {
					record.PythonBuildSystemSeen = data.buildSystemPresent
				}
				c.records = append(c.records, record)
			}
		}
		slices.SortFunc(c.records, func(a, b ProjectRecord) int { return strings.Compare(a.Project.ID, b.Project.ID) })
	}
	// Adapter metadata and source callbacks need not survive the returned report.
	c.paths = nil
	c.files = nil
	c.fileSizes = nil
	c.inventory = nil
	return &c.report, nil
}

// Include diagnostics and the report envelope in the serialized-byte bound.
// Drop lexical tails so arrival order never changes which projects survive.
func (c *Collector) boundOutput() {
	encoded, _ := json.Marshal(&c.report)
	if len(encoded) <= MaxOutputBytes {
		return
	}
	c.diagnostic("report-limit", "The retained declaration report limit was reached.")
	for i := range c.report.Projects {
		for j := range c.report.Projects[i].References {
			r := &c.report.Projects[i].References[j]
			if r.TargetStatus == "missing" {
				r.TargetStatus, r.State = "unresolved", "unresolved"
			}
		}
	}
	jsonorder.Sort(c.report.Diagnostics)
	encoded, _ = json.Marshal(&c.report)
	size := len(encoded)
	// Leave room for counter digit growth while subtracting complete records.
	for size > MaxOutputBytes-256 && len(c.report.Projects) > 0 {
		last := len(c.report.Projects) - 1
		p := c.report.Projects[last]
		data, _ := json.Marshal(p)
		size -= len(data)
		c.report.Coverage.RetainedObservations -= len(p.Requirements) + len(p.References) + len(p.Interfaces)
		if c.report.EcosystemBudgets {
			c.budgetOmit(manifestFamily(p.ID), "output_bytes")
		}
		c.OmitPath(p.ID)
		c.report.Projects = c.report.Projects[:last]
	}
	for size > MaxOutputBytes-256 && len(c.report.Diagnostics) > 1 {
		last := len(c.report.Diagnostics) - 1
		data, _ := json.Marshal(c.report.Diagnostics[last])
		size -= len(data)
		c.report.Coverage.OmittedDiagnostics++
		c.report.Diagnostics = c.report.Diagnostics[:last]
	}
}

func Parse(name string, content []byte) *Document {
	base := path.Base(name)
	switch base {
	case "package.json":
		return ParseNPM(name, content)
	case "go.mod", "go.work":
		return ParseGo(name, content)
	case "pyproject.toml", "setup.py":
		return ParsePython(name, content)
	case "setup.cfg":
		return ParsePythonSetupCfg(name, content)
	case "Pipfile":
		return ParsePipfile(name, content)
	case "Cargo.toml":
		return ParseCargo(name, content)
	case "Kbuild", "Kconfig":
		return ParseKernelMarker(name, content)
	case "Makefile", "GNUmakefile", "makefile", "Makefile.am", "BUILD", "BUILD.bazel", "BUCK", "BUCK.v2":
		return ParseNativeBuild(name, content)
	// Ruby
	case "Gemfile":
		return ParseRuby(name, content)
	case "application.rb":
		return ParseRailsApp(name, content)
	// PHP
	case "composer.json":
		return ParsePHP(name, content)
	// Swift
	case "Package.swift":
		return ParseSwift(name, content)
	// Dart/Flutter
	case "pubspec.yaml":
		return ParseDart(name, content)
	// Elixir
	case "mix.exs":
		return ParseElixir(name, content)
	// Erlang
	case "rebar.config":
		return ParseErlang(name, content)
	// Scala
	case "build.sbt":
		return ParseScala(name, content)
	// Haskell
	case "stack.yaml":
		return ParseHaskell(name, content)
	// CMake
	case "CMakeLists.txt", "meson.build", "configure.ac":
		return ParseCMake(name, content)
	// Deno
	case "deno.json", "deno.jsonc":
		return ParseDeno(name, content)
	// Bazel (root-level only)
	case "MODULE.bazel", "WORKSPACE":
		return ParseBazel(name, content)
	// Zig
	case "build.zig":
		return ParseZig(name, content)
	// Julia
	case "Project.toml":
		return ParseJulia(name, content)
	// R
	case "DESCRIPTION":
		return ParseR(name, content)
	// Clojure
	case "deps.edn", "project.clj":
		return ParseClojure(name, content)
	// Perl
	case "cpanfile", "Makefile.PL":
		return ParsePerl(name, content)
	}
	if strings.HasPrefix(base, "requirements") && strings.HasSuffix(base, ".txt") {
		return ParsePython(name, content)
	}
	if strings.HasSuffix(base, ".txt") && path.Base(path.Dir(name)) == "requirements" {
		return ParsePython(name, content)
	}
	if strings.HasSuffix(base, ".gemspec") {
		return ParseRuby(name, content)
	}
	if strings.HasSuffix(base, ".cabal") {
		return ParseHaskell(name, content)
	}
	if projects.IsDotnet(name) || projects.IsJVM(name) {
		return fromLegacy(name, projects.Parse(name, content))
	}
	return nil
}

func fromLegacy(name string, legacy projects.Document) *Document {
	kind := "configuration"
	if projects.IsDotnet(name) {
		kind = "dotnet-configuration"
	} else if projects.IsJVM(name) {
		kind = "jvm-configuration"
	}
	d := NewDocument(name, kind)
	d.workspaceDeclared = legacy.WorkspaceDeclared
	d.Data = legacyData{}
	for _, diagnostic := range legacy.Diagnostics {
		AddDiagnostic(d, diagnostic.Code, "An existing project reader reported incomplete or unsupported declarations.")
	}
	for _, p := range legacy.Projects {
		if p.ID != name {
			continue
		}
		d.Project.Kind = p.Kind
		d.Project.MavenExtensions = p.MavenExtensions
		d.Project.MavenConditions = p.MavenConditions
		for _, r := range p.Requirements {
			addLegacyRequirement(d, r)
		}
		for _, r := range p.References {
			addLegacyReference(d, r)
		}
		for _, iface := range p.Interfaces {
			AddInterface(d, Interface{Kind: iface.Kind, Name: iface.Name, Target: iface.Target, State: iface.State, Evidence: iface.Evidence, Condition: iface.Condition, StartLine: iface.Line, EndLine: iface.Line})
		}
	}
	for _, r := range legacy.Requirements {
		addLegacyRequirement(d, r)
	}
	for _, r := range legacy.References {
		addLegacyReference(d, r)
	}
	if d.Project.Kind == "maven" {
		for _, requirement := range d.Project.Requirements {
			if requirement.Kind == "maven-artifactId" && requirement.Condition == "" && mavenArtifactName.MatchString(requirement.Value) {
				d.Project.Name = requirement.Value
				break
			}
		}
	}
	if strings.HasPrefix(path.Base(name), "settings.gradle") {
		for _, requirement := range d.Project.Requirements {
			if requirement.Kind == "gradle-root-name" && requirement.Condition == "" && mavenArtifactName.MatchString(requirement.Value) {
				d.Project.Name = requirement.Value
				break
			}
		}
	}
	if len(legacy.Diagnostics) > 0 {
		d.Parsed = false
	}
	return d
}

type legacyData struct{}

func resolveLegacy(docs []*Document, files map[string]bool, sizes map[string]int64) {
	dirs := map[string]bool{}
	for filename := range files {
		for dir := path.Dir(filename); !dirs[dir]; dir = path.Dir(dir) {
			dirs[dir] = true
			if dir == "." || dir == "/" {
				break
			}
		}
	}
	for _, d := range docs {
		if _, ok := d.Data.(legacyData); !ok || d.Project == nil {
			continue
		}
		for i := range d.Project.References {
			r := &d.Project.References[i]
			if r.Target == "" {
				r.TargetStatus = "unresolved"
				continue
			}
			target := path.Clean(r.Target)
			if strings.HasPrefix(target, "/") || target == ".." || strings.HasPrefix(target, "../") || strings.ContainsAny(target, "\\:\x00\r\n") {
				r.Target = ""
				r.TargetStatus = "unresolved"
				r.State = "unresolved"
				AddDiagnostic(d, "invalid-reference-target", "A declaration target is not a path within the selected inventory.")
				continue
			}
			r.Target = target
			present := files[target]
			if r.Kind == "gradle-module" {
				present = dirs[target]
			}
			r.TargetStatus = "missing"
			if present {
				r.TargetStatus = "present"
				r.TargetBytes = sizes[target]
			}
			if r.State == "declared" {
				r.State = "missing"
				if present {
					r.State = "resolved"
				}
			}
		}
	}
}

// resolveGradleNames propagates rootProject.name from settings.gradle documents
// to gradle build.gradle projects at the same root that have no name yet.
func resolveGradleNames(docs []*Document) {
	settingsNames := map[string]string{}
	for _, d := range docs {
		if d.Project == nil || d.Project.Name == "" {
			continue
		}
		if !strings.HasPrefix(path.Base(d.Project.ID), "settings.gradle") {
			continue
		}
		settingsNames[d.Project.Root] = d.Project.Name
	}
	for _, d := range docs {
		if d.Project == nil || d.Project.Kind != "gradle" || d.Project.Name != "" {
			continue
		}
		if name, ok := settingsNames[d.Project.Root]; ok {
			d.Project.Name = name
		}
	}
}

// New declaration reports withhold raw build conditions. Existing project
// reports retain their established contract for callers that require them.
func legacyCondition(value string) string {
	if value != "" {
		return "condition-present; expression-withheld"
	}
	return ""
}

var legacyHostPath = regexp.MustCompile(`(?:[A-Za-z]:[/\\]|\\|(^|[\s"'(=@])/)`)
var mavenArtifactName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,255}$`)

func unsafeLegacyText(value string) bool {
	return strings.Contains(value, "://") || strings.IndexFunc(value, unicode.IsControl) >= 0 || legacyHostPath.MatchString(value)
}
func addLegacyRequirement(d *Document, r Requirement) {
	r.Condition = legacyCondition(r.Condition)
	safeValue := func(s string) string {
		if !unsafeLegacyText(s) {
			return s
		}
		r.State = "unresolved"
		AddDiagnostic(d, "legacy-value-withheld", "A declaration value contains unsupported path, URL, or control text and was withheld.")
		return "[value-withheld]"
	}
	r.Value = safeValue(r.Value)
	if q := r.Maven; q != nil {
		safeQualifier := func(v *string) *string {
			if v == nil {
				return nil
			}
			return new(safeValue(*v))
		}
		r.Maven = &MavenDependencyQualifiers{Scope: safeQualifier(q.Scope), Optional: safeQualifier(q.Optional), Type: safeQualifier(q.Type), Classifier: safeQualifier(q.Classifier)}
	}
	AddRequirement(d, r)
}
func addLegacyReference(d *Document, r Reference) {
	// This exact label is generated by the Gradle settings parser, not a
	// source expression. All other conditions remain redacted.
	if !(r.Kind == "gradle-module" && (path.Base(r.Evidence) == "settings.gradle" || path.Base(r.Evidence) == "settings.gradle.kts") && r.Condition == "Gradle script evaluation") {
		r.Condition = legacyCondition(r.Condition)
	}
	// A successfully normalized target is already proven confined to the
	// selected inventory. Backslashes in such references are ordinary MSBuild
	// separators, not host-path evidence.
	unsafe := r.Target == "" && unsafeLegacyText(r.Value)
	if r.Target == "" || unsafe {
		r.Value = "[unresolved-path-withheld]"
		r.State = "unresolved"
		r.Target = ""
		if unsafe {
			AddDiagnostic(d, "legacy-reference-withheld", "A declaration reference contains unsupported path, URL, or control text and was withheld.")
		}
	}
	AddReference(d, r)
}
