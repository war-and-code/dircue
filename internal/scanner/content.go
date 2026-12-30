package scanner

import (
	"cmp"
	"container/heap"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/artifacts"
	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/pathrole"
	"github.com/war-and-code/dircue/v2/internal/projects"
	"github.com/war-and-code/dircue/v2/internal/shapes"
	enry "github.com/war-and-code/dircue/v2/internal/third_party/go-enry"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing/filemode"
)

// ContentOptions selects optional readers independently of the metadata inventory.
type ContentOptions struct {
	Source, Revision, Tree           string
	ErrorPolicy                      ErrorPolicy
	TreeSize, Top                    int
	MaxFileBytes                     int64
	Shapes, Artifacts, SuppressNames bool
}

type Population struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}
type HotPrefix struct {
	Path string `json:"path"`
	Population
	Category  string `json:"dominant_category"`
	Extension string `json:"dominant_extension"`
}
type ContentReport struct {
	Version            string                   `json:"version"`
	Source             string                   `json:"source"`
	Tree               string                   `json:"tree,omitempty"`
	Status             string                   `json:"status"`
	TreeSize           int                      `json:"tree_size"`
	Overflow           bool                     `json:"overflow"`
	Total              Population               `json:"total"`
	Categories         map[string]Population    `json:"categories"`
	Extensions         map[string]Population    `json:"extensions"`
	ManifestRoles      map[string]Population    `json:"manifest_roles"`
	ProjectSourceRoles map[string]Population    `json:"project_source_roles"`
	Above              map[string]Population    `json:"above_bytes"`
	Largest            int64                    `json:"largest_file_bytes"`
	Prefixes           []HotPrefix              `json:"prefixes"`
	Omissions          map[string]int64         `json:"omissions"`
	Shapes             *[]shapes.Observation    `json:"shapes,omitempty"`
	Artifacts          *[]artifacts.Observation `json:"artifacts,omitempty"`
}

const maxContentExtensions = 1024
const maxContentCandidates = 32

type contentCandidate struct {
	job
	priority int
}

type contentPool struct {
	files      []contentCandidate
	candidates int64
}

func (p *contentPool) add(j job, priority int) {
	p.candidates++
	if len(j.path) > 2048 || !utf8.ValidString(j.path) {
		return
	}
	compare := func(a, b contentCandidate) int {
		if a.priority != b.priority {
			return cmp.Compare(a.priority, b.priority)
		}
		return strings.Compare(a.path, b.path)
	}
	candidate := contentCandidate{j, priority}
	if len(p.files) == maxContentCandidates && compare(candidate, p.files[len(p.files)-1]) >= 0 {
		return
	}
	i, _ := slices.BinarySearchFunc(p.files, candidate, compare)
	p.files = slices.Insert(p.files, i, candidate)
	if len(p.files) > maxContentCandidates {
		p.files = p.files[:maxContentCandidates]
	}
}

type contentSummary struct {
	Population
	categories, extensions map[string]Population
	retained               extensionHeap
}

// Allocate this max-heap only on overflow. Its root is the first extension
// to evict when a lexically earlier extension arrives.
type extensionHeap []string

func (h extensionHeap) Len() int           { return len(h) }
func (h extensionHeap) Less(i, j int) bool { return h[i] > h[j] }
func (h extensionHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *extensionHeap) Push(x any)        { *h = append(*h, x.(string)) }
func (h *extensionHeap) Pop() any {
	last := len(*h) - 1
	x := (*h)[last]
	*h = (*h)[:last]
	return x
}

func increment(m map[string]Population, k string, n int64) {
	p := m[k]
	p.Files++
	p.Bytes += n
	m[k] = p
}
func (s *contentSummary) add(category, ext string, n int64) {
	s.Files++
	s.Bytes += n
	increment(s.categories, category, n)
	increment(s.extensions, s.extensionBucket(ext), n)
}

func (s *contentSummary) extensionBucket(ext string) string {
	const other = "(other)"
	if len(ext) > 64 || !utf8.ValidString(ext) {
		return other
	}
	if len(s.extensions) < maxContentExtensions || s.extensions[ext].Files > 0 {
		return ext
	}
	if s.retained == nil {
		if len(s.extensions) == maxContentExtensions && s.extensions[other].Files > 0 {
			return ext
		}
		s.retained = make(extensionHeap, 0, maxContentExtensions)
		for key := range s.extensions {
			if key != other {
				s.retained = append(s.retained, key)
			}
		}
		heap.Init(&s.retained)
	}
	evicted := s.retained[0]
	if ext > evicted {
		return other
	}
	s.retained[0] = ext
	heap.Fix(&s.retained, 0)
	p, drop := s.extensions[other], s.extensions[evicted]
	p.Files += drop.Files
	p.Bytes += drop.Bytes
	s.extensions[other] = p
	delete(s.extensions, evicted)
	return ext
}

func dominant(m map[string]Population) string {
	key := ""
	for k, v := range m {
		if old := m[key]; v.Bytes > old.Bytes || v.Bytes == old.Bytes && (v.Files > old.Files || v.Files == old.Files && k < key) {
			key = k
		}
	}
	return key
}

type contentCollector struct {
	opts              ContentOptions
	report            *ContentReport
	all               contentSummary
	prefix            contentSummary
	prefixName        string
	shapes, artifacts contentPool
}

func (c *contentCollector) omit(reason string, n int64) {
	if n > 0 {
		c.report.Omissions[reason] += n
		c.report.Status = "partial"
	}
}
func (c *contentCollector) finishPrefix() {
	if c.prefix.Files == 0 {
		return
	}
	p := HotPrefix{c.prefixName, c.prefix.Population, dominant(c.prefix.categories), dominant(c.prefix.extensions)}
	if other := c.prefix.extensions["(other)"]; other.Files > 0 {
		// The combined bucket bounds every individual omitted extension.
		leader := c.prefix.extensions[p.Extension]
		if other.Bytes > leader.Bytes || other.Bytes == leader.Bytes && other.Files >= leader.Files {
			p.Extension = "(unknown)"
		}
	}
	r := c.report
	r.Prefixes = append(r.Prefixes, p)
	slices.SortFunc(r.Prefixes, func(a, b HotPrefix) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), strings.Compare(a.Path, b.Path))
	})
	r.Prefixes = r.Prefixes[:min(c.opts.Top, len(r.Prefixes))]
	c.prefix = contentSummary{}
}
func manifestCandidate(name string) bool {
	// Shared toolchain and registry configuration can occur far above any
	// project. Its presence alone must not attach a whole tree of sources.
	switch strings.ToLower(path.Base(name)) {
	case "global.json", "directory.build.props", "directory.build.targets", "directory.packages.props",
		"nuget.config", "packages.config", "gradle.properties", "gradle-wrapper.properties", "toolchains.xml":
		return false
	}
	return projects.IsManifest(name) || declarations.IsManifest(name)
}

// A directory can have multiple manifest candidates. Never pick their role
// by enumeration order or attribute a test project to a primary sibling.
func mergeManifestRole(role, name string) string {
	next := pathrole.Of(name)
	if role != "" && role != next {
		return "mixed"
	}
	return next
}
func contentCategory(name, ext string, manifest, attached bool) string {
	if manifest {
		return "manifest_candidate"
	}
	base := strings.ToLower(path.Base(name))
	switch base {
	case ".gitlab-ci.yml", "jenkinsfile", "dockerfile", "containerfile", "compose.yaml", "compose.yml",
		"docker-compose.yml", "docker-compose.yaml", "chart.yaml", "kustomization.yaml":
		return "infrastructure"
	}
	if strings.HasPrefix(base, "dockerfile.") || strings.HasPrefix(base, "containerfile.") ||
		(ext == ".yml" || ext == ".yaml") && (strings.HasPrefix(name, ".github/workflows/") || strings.HasPrefix(name, ".circleci/")) {
		return "infrastructure"
	}
	switch ext {
	case ".tf", ".tfvars", ".bicep", ".hcl", ".dockerfile", ".containerfile":
		return "infrastructure"
	case ".xml", ".json", ".jsonl", ".ndjson", ".json5", ".yml", ".yaml", ".csv", ".tsv", ".parquet", ".avro", ".sqlite", ".db":
		return "structured_data"
	case ".txt", ".log", ".out":
		return "text_log"
	case ".md", ".adoc", ".rst", ".pdf", ".doc", ".docx", ".rtf":
		return "documentation"
	case ".jar", ".war", ".ear", ".nupkg", ".whl", ".zip", ".tar", ".gz", ".tgz", ".rar", ".bz2", ".xz", ".zst", ".zstd", ".7z", ".aar", ".deb", ".rpm", ".gem":
		return "archive"
	case ".exe", ".dll", ".class", ".so", ".dylib", ".o", ".a", ".wasm", ".bin":
		return "compiled"
	case ".mp4", ".mp3", ".mov", ".webm", ".wav", ".png", ".jpg", ".jpeg", ".svg", ".gif", ".webp", ".tiff":
		return "media"
	}
	if base == "readme" || base == "license" {
		return "documentation"
	}
	for _, lang := range enry.GetLanguagesByExtension(name, nil, nil) {
		if enry.GetLanguageType(lang) == enry.Programming {
			if attached {
				return "project_source"
			}
			return "unattached_source"
		}
	}
	return "other"
}

// Prefer extensions handled by the readers, then other compiled forms,
// executables and finally ambiguous extensionless names. Exclude known text
// even when marked executable. No payload reads are needed for selection.
func artifactPriority(name, ext, category string, executable bool) (int, bool) {
	switch ext {
	case ".jar", ".war", ".ear", ".zip", ".exe", ".dll", ".so", ".dylib", ".bin":
		return 0, true
	case ".sh", ".bash", ".zsh", ".py", ".rb", ".pl", ".js", ".ts", ".ps1", ".bat", ".cmd":
		return 0, false
	}
	if category == "compiled" {
		return 1, true
	}
	if ext == ".out" && executable {
		return 2, true
	}
	if category != "other" || (!executable && ext != "(none)") {
		return 0, false
	}
	switch strings.ToLower(path.Base(name)) {
	case "authors", "build", "changelog", "codeowners", "contributing", "copying", "gemfile", "gradlew", "makefile", "mvnw", "notice", "procfile", "workspace":
		return 0, false
	}
	if executable {
		return 2, true
	}
	return 3, true
}

func (c *contentCollector) observe(j job, projectRole string, executable bool) error {
	if j.size < 0 || c.all.Bytes > math.MaxInt64-j.size {
		return errors.New("content byte total out of range")
	}
	ext := strings.ToLower(path.Ext(j.path))
	if ext == "" {
		ext = "(none)"
	}
	manifest := manifestCandidate(j.path)
	category := contentCategory(j.path, ext, manifest, projectRole != "")
	c.all.add(category, ext, j.size)
	if prefix, _, ok := strings.Cut(j.path, "/"); ok {
		if prefix != c.prefixName {
			c.finishPrefix()
			c.prefixName = prefix
			c.prefix = contentSummary{categories: map[string]Population{}, extensions: map[string]Population{}}
		}
		c.prefix.add(category, ext, j.size)
	}
	r := c.report
	if manifest {
		increment(r.ManifestRoles, pathrole.Of(j.path), j.size)
	}
	if category == "project_source" {
		if local := pathrole.Classify(j.path); local != "" {
			projectRole = local
		}
		increment(r.ProjectSourceRoles, projectRole, j.size)
	}
	r.Largest = max(r.Largest, j.size)
	for _, threshold := range []struct {
		n int64
		k string
	}{{1 << 20, "1048576"}, {10 << 20, "10485760"}, {100 << 20, "104857600"}} {
		if j.size > threshold.n {
			increment(r.Above, threshold.k, j.size)
		}
	}
	if c.opts.Shapes && (ext == ".xml" || ext == ".jsonl" || ext == ".ndjson") {
		c.shapes.add(j, 0)
	}
	if c.opts.Artifacts {
		if priority, ok := artifactPriority(j.path, ext, category, executable); ok {
			c.artifacts.add(j, priority)
		}
	}
	return nil
}

func (c *contentCollector) inspect(ctx context.Context, root *os.Root, pool contentPool, kind string, limit, total int64) error {
	c.omit(kind+"_selection_limit", pool.candidates-int64(len(pool.files)))
	for _, j := range pool.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if c.opts.MaxFileBytes > 0 && j.size > c.opts.MaxFileBytes {
			c.omit(kind+"_file_size_limit", 1)
			continue
		}
		n := min(limit, j.size)
		if n > total {
			c.omit(kind+"_byte_limit", 1)
			continue
		}
		total -= n
		var data []byte
		var size int64
		var err error
		if j.read != nil {
			data, size, err = j.read(n)
		} else {
			data, _, size, err = readBoundedSize(root, j.path, n-1)
		}
		if err != nil || size != j.size || int64(len(data)) != n {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			if c.opts.ErrorPolicy != ErrorPolicyContinue {
				return fmt.Errorf("cannot read consistent %s extent for %q", kind, j.path)
			}
			c.omit(kind+"_read_failed", 1)
			continue
		}
		if kind == "shapes" {
			o := shapes.InspectWithOptions(ctx, j.path, size, data, shapes.Options{SuppressNames: c.opts.SuppressNames})
			*c.report.Shapes = append(*c.report.Shapes, o)
			if o.Status != "complete" {
				c.omit("shapes_"+o.StopReason, 1)
			}
		} else {
			o := artifacts.Inspect(ctx, j.path, size, data)
			*c.report.Artifacts = append(*c.report.Artifacts, o)
			if o.Status != "complete" {
				c.omit("artifacts_"+o.Status, 1)
			}
		}
	}
	return ctx.Err()
}

// Read directory names in fixed batches. A first pass identifies manifests
// independent of filesystem enumeration order without retaining sibling paths.
func (c *contentCollector) directory(ctx context.Context, root *os.Root, dir, inheritedRole string, depth int) error {
	if depth > 256 {
		c.omit("directory_depth_limit", 1)
		return nil
	}
	var localRole string
	pass := func(probe bool) error {
		f, err := root.Open(dir)
		if err != nil {
			return err
		}
		defer f.Close()
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			batch, err := f.ReadDir(128)
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			for _, e := range batch {
				if e.Type()&os.ModeSymlink != 0 || e.Name() == ".git" {
					continue
				}
				name := e.Name()
				if dir != "." {
					name = dir + "/" + name
				}
				if probe && (e.IsDir() || !manifestCandidate(name)) {
					continue
				}
				if !utf8.ValidString(e.Name()) {
					if probe {
						continue
					}
					c.omit("invalid_path", 1)
					continue
				}
				if e.IsDir() {
					if err := c.directory(ctx, root, name, inheritedRole, depth+1); err != nil {
						if c.opts.ErrorPolicy != ErrorPolicyContinue || ctx.Err() != nil {
							return err
						}
						c.omit("directory_unreadable", 1)
					}
					continue
				}
				info, err := e.Info()
				if err != nil {
					if c.opts.ErrorPolicy != ErrorPolicyContinue {
						return err
					}
					if !probe {
						c.omit("metadata_unreadable", 1)
					}
					continue
				}
				if !info.Mode().IsRegular() {
					continue
				}
				if probe {
					localRole = mergeManifestRole(localRole, name)
					continue
				}
				if err := c.observe(job{path: name, size: info.Size()}, inheritedRole, info.Mode()&0111 != 0); err != nil {
					return err
				}
			}
		}
	}
	if err := pass(true); err != nil {
		return err
	}
	if localRole != "" {
		inheritedRole = localRole
	}
	return pass(false)
}

func (c *contentCollector) git(ctx context.Context, s *gitSnapshot) error {
	w := newGitTreeIterator(s.storage, s.tree)
	roles := []string{}
	enter := func() error {
		frame := w.stack[len(w.stack)-1]
		role := ""
		for _, e := range frame.tree.Entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if e.Mode == filemode.Regular || e.Mode == filemode.Executable || e.Mode == filemode.Deprecated {
				name := path.Join(frame.base, e.Name)
				if manifestCandidate(name) {
					role = mergeManifestRole(role, name)
				}
			}
		}
		if role == "" && len(roles) > 0 {
			role = roles[len(roles)-1]
		}
		roles = append(roles, role)
		return nil
	}
	if err := enter(); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, e, err := w.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if e.Mode == filemode.Dir {
			roles = roles[:len(w.stack)-1]
			if err := enter(); err != nil {
				return err
			}
			continue
		}
		roles = roles[:len(w.stack)]
		if e.Mode != filemode.Regular && e.Mode != filemode.Executable && e.Mode != filemode.Deprecated {
			continue
		}
		n, err := s.storage.EncodedObjectSize(e.Hash)
		if err != nil {
			if c.opts.ErrorPolicy != ErrorPolicyContinue {
				return err
			}
			c.omit("git_object_unreadable", 1)
			continue
		}
		j := job{path: name, size: n}
		if c.opts.Artifacts || c.opts.Shapes {
			j.read = func(limit int64) ([]byte, int64, error) { return s.lanes.read(ctx, e.Hash, name, limit) }
		}
		if err := c.observe(j, roles[len(roles)-1], e.Mode == filemode.Executable); err != nil {
			return err
		}
	}
}

// Content inventories selected regular files without retaining an entry per file.
func Content(ctx context.Context, dir string, opts ContentOptions) (out *ContentReport, err error) {
	if opts.Source == "" {
		opts.Source = "auto"
	}
	if opts.ErrorPolicy == "" {
		opts.ErrorPolicy = ErrorPolicyFail
	}
	if opts.TreeSize == 0 {
		opts.TreeSize = DefaultMaxTreeSize
	}
	if opts.Top == 0 {
		opts.Top = 10
	}
	if opts.Source != "auto" && opts.Source != "git" && opts.Source != "directory" || opts.ErrorPolicy != ErrorPolicyFail && opts.ErrorPolicy != ErrorPolicyContinue || opts.Top < 1 || opts.Top > 100 || opts.TreeSize < 1 || opts.MaxFileBytes < 0 || opts.SuppressNames && !opts.Shapes {
		return nil, errors.New("invalid content options")
	}
	if opts.Revision != "" && opts.Tree != "" || strings.Contains(opts.Revision, ":") || opts.Source == "directory" && (opts.Revision != "" || opts.Tree != "") {
		return nil, errors.New("invalid Git content selection")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	snapshot, warning, err := openGitSnapshot(ctx, abs, Options{Source: opts.Source, Revision: opts.Revision, Tree: opts.Tree, ErrorPolicy: opts.ErrorPolicy, MaxTreeSize: opts.TreeSize}, false, 1)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := snapshot.close(); err == nil && closeErr != nil {
			out = nil
			err = closeErr
		}
	}()
	c := newContentCollector(opts)
	r := c.report
	if warning != nil {
		c.omit(warning.Code, 1)
	}
	var root *os.Root
	if snapshot != nil {
		r.Source = "git"
		r.Tree = snapshot.tree.Hash.String()
		err = c.git(ctx, snapshot)
	} else {
		root, err = os.OpenRoot(abs)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		err = c.directory(ctx, root, ".", "", 0)
	}
	if err != nil {
		return nil, err
	}
	return c.finish(ctx, root)
}

func newContentCollector(opts ContentOptions) *contentCollector {
	r := &ContentReport{Version: "content-v1", Source: "directory", Status: "complete", TreeSize: opts.TreeSize, ManifestRoles: map[string]Population{}, ProjectSourceRoles: map[string]Population{}, Above: map[string]Population{"1048576": {}, "10485760": {}, "104857600": {}}, Prefixes: []HotPrefix{}, Omissions: map[string]int64{}}
	return &contentCollector{opts: opts, report: r, all: contentSummary{categories: map[string]Population{}, extensions: map[string]Population{}}}
}

func (c *contentCollector) finish(ctx context.Context, root *os.Root) (*ContentReport, error) {
	opts, r := c.opts, c.report
	c.finishPrefix()
	r.Total = c.all.Population
	r.Categories = c.all.categories
	r.Extensions = c.all.extensions
	r.Overflow = r.Total.Files >= int64(opts.TreeSize)
	c.omit("extension_detail_limit", r.Extensions["(other)"].Files)
	if opts.Shapes {
		r.Shapes = &[]shapes.Observation{}
		if err := c.inspect(ctx, root, c.shapes, "shapes", shapes.MaxBytes, 8<<20); err != nil {
			return nil, err
		}
	}
	if opts.Artifacts {
		r.Artifacts = &[]artifacts.Observation{}
		if err := c.inspect(ctx, root, c.artifacts, "artifacts", artifacts.MaxInputBytes, 64<<20); err != nil {
			return nil, err
		}
	}
	return r, ctx.Err()
}
