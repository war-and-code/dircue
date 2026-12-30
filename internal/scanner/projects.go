package scanner

import (
	"bytes"
	"context"
	"fmt"
	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/discovery"
	"github.com/war-and-code/dircue/v2/internal/formats"
	"github.com/war-and-code/dircue/v2/internal/projects"
	"github.com/war-and-code/dircue/v2/internal/registries"
	"github.com/war-and-code/dircue/v2/internal/resolution"
	"github.com/war-and-code/dircue/v2/internal/rules"
	enry "github.com/war-and-code/dircue/v2/internal/third_party/go-enry"
	"os"
	"path"
	"strings"
)

// Project manifests have their own selection policy. In particular, XML
// manifests remain visible even when XML is excluded from language statistics.
func analyzeFile(ctx context.Context, root *os.Root, item job, opts Options) (result, error) {
	var formatFile *formats.Candidate
	if opts.Formats {
		formatFile = formatCandidate(root, item)
	}
	if opts.FormatsOnly {
		if err := ctx.Err(); err != nil {
			return result{}, err
		}
		return result{path: item.path, skipped: true, formatFile: formatFile}, nil
	}
	var declarationFile *declarations.Candidate
	if opts.Declarations {
		declarationFile = declarationCandidate(root, item)
	}
	if opts.DeclarationsOnly {
		if err := ctx.Err(); err != nil {
			return result{}, err
		}
		return result{path: item.path, skipped: true, declarationSelected: true, declarationFile: declarationFile}, nil
	}
	var registryFile, registrySource *registries.Candidate
	if opts.Registries {
		registryFile = registryCandidate(root, item)
		registrySource = registryFile
		if registrySource == nil {
			registrySource = registrySourceCandidate(root, item)
		}
	}
	var ruleFile *rules.File
	originalRead := item.read
	if opts.Rules != nil {
		ruleFile = &rules.File{Path: item.path, Size: item.size}
	}
	var metadata *discovery.File
	if opts.Discovery && !opts.ResolutionOnly {
		// Evaluate the vendor path rule once, in this worker, for discovery,
		// assessment, and language statistics.
		vendorPath := enry.IsVendor(item.path)
		item.vendorPath = &vendorPath
		metadata = &discovery.File{Path: item.path, Size: item.size, Vendored: item.attrs.vendored, Generated: item.attrs.generated, Documentation: item.attrs.documentation, VendorPath: &vendorPath}
		if opts.DiscoveryOnly {
			if err := ctx.Err(); err != nil {
				return result{}, err
			}
			return result{path: item.path, skipped: true, discoveryFile: metadata}, nil
		}
	}
	if opts.RegistriesOnly || opts.ResolutionOnly {
		if err := ctx.Err(); err != nil {
			return result{}, err
		}
		return result{
			path: item.path, skipped: true, inventorySize: item.size, discoveryFile: metadata,
			registryFile: registryFile, registrySource: registrySource,
			declarationSelected: opts.Declarations, declarationFile: declarationFile,
		}, nil
	}
	if opts.RulesOnly {
		if err := ctx.Err(); err != nil {
			return result{}, err
		}
		return result{path: item.path, skipped: true, discoveryFile: metadata, rulesFile: ruleFile, rulesRead: originalRead}, nil
	}
	if opts.Projects || opts.Structure != nil {
		item.read = cachedFileReader(root, item, opts.RunCounters)
	}
	value, err := analyzeFileBase(ctx, root, item, opts)
	value.formatFile = formatFile
	value.declarationFile = declarationFile
	value.declarationSelected = opts.Declarations
	value.discoveryFile = metadata
	value.registryFile = registryFile
	value.registrySource = registrySource
	if err != nil && registryFile != nil {
		err = registryReadError(err)
	}
	if ruleFile != nil {
		value.rulesFile, value.rulesRead = ruleFile, originalRead
	}
	if err != nil || !opts.Projects || !projects.IsManifest(item.path) {
		return value, err
	}
	limit := projects.MaxManifestBytes
	if opts.MaxFileBytes > 0 {
		limit = min(limit, opts.MaxFileBytes)
	}
	if item.size > limit {
		value.projectDocument.Diagnostics = append(value.projectDocument.Diagnostics, projects.Diagnostic{Path: item.path, Code: "manifest_too_large", Message: "manifest omitted because it exceeds the configured read limit"})
		return value, nil
	}
	var data []byte
	var size int64
	if item.read != nil {
		data, size, err = item.read(limit + 1)
	} else {
		data, _, size, err = readBoundedSize(root, item.path, limit)
	}
	if err != nil {
		if registryFile != nil {
			err = registryReadError(err)
		}
		return value, recoverable(err)
	}
	if size > limit || int64(len(data)) > limit {
		value.projectDocument.Diagnostics = append(value.projectDocument.Diagnostics, projects.Diagnostic{Path: item.path, Code: "manifest_too_large", Message: "manifest omitted because it exceeds the configured read limit"})
		return value, nil
	}
	if int64(len(data)) != size {
		value.projectDocument.Diagnostics = append(value.projectDocument.Diagnostics, projects.Diagnostic{Path: item.path, Code: "incomplete_manifest", Message: "manifest changed or could not be completely read"})
		return value, nil
	}
	value.inventorySize = size
	value.projectDocument = projects.Parse(item.path, data)
	if declarationFile != nil && (projects.IsDotnet(item.path) || projects.IsJVM(item.path)) {
		declarationFile.Legacy = &value.projectDocument
		if opts.ResolutionUnits && resolution.IsInput(item.path) {
			input := observedInput(item.path, item.size, data, size)
			value.legacyInput = &input
			opts.ManifestFacts.Observe(item.path, input.Status, data)
		} else if opts.ResolutionUnits && (resolution.IsAdapterInput(item.path) || resolution.IsGradleInput(item.path)) {
			value.legacyAdapter = data
		}
	}
	return value, nil
}

func contentRole(filename, language string, vendored, generated, documentation bool) string {
	if vendored {
		return "vendored"
	}
	if generated {
		return "generated"
	}
	if projects.IsManifest(filename) {
		return "configuration"
	}
	if documentation {
		return "documentation"
	}
	if language == "" {
		return "unknown"
	}
	switch enry.GetLanguageType(language) {
	case enry.Programming, enry.Markup:
		lower := "/" + strings.ToLower(filename)
		base := strings.ToLower(path.Base(filename))
		if strings.Contains(lower, "/test/") || strings.Contains(lower, "/tests/") || strings.Contains(lower, "/src/test/") || strings.HasSuffix(base, "_test.go") || strings.HasSuffix(base, "test.java") || strings.HasSuffix(base, "tests.cs") || strings.HasSuffix(base, "spec.cs") {
			return "test"
		}
		return "source"
	case enry.Data:
		return "data"
	case enry.Prose:
		return "documentation"
	default:
		return "unknown"
	}
}

// A per-file cache lets optional consumers reuse complete reads. It is released
// when that scanner job finishes and is never shared across goroutines.
func cachedFileReader(root *os.Root, item job, counters *RunCounters) func(int64) ([]byte, int64, error) {
	original := item.read
	var cached []byte
	var size int64
	loaded := false
	return func(limit int64) ([]byte, int64, error) {
		if loaded && (int64(len(cached)) >= limit || int64(len(cached)) == size) {
			return cached[:min(int64(len(cached)), limit)], size, nil
		}
		var data []byte
		var actual int64
		var err error
		var workerBytes int64
		if original != nil {
			data, actual, err = original(limit)
			workerBytes = int64(len(data))
		} else {
			data, _, actual, err = readBoundedSize(root, item.path, limit)
			workerBytes = int64(len(data))
			if int64(len(data)) > limit {
				data = data[:limit]
			}
		}
		if counters != nil {
			counters.WorkerSourceReads.Add(1)
			counters.WorkerSourceBytes.Add(workerBytes)
		}
		if err != nil {
			return nil, 0, err
		}
		if loaded && (actual != size || !bytes.HasPrefix(data, cached)) {
			return nil, 0, fmt.Errorf("%s changed during profiling", item.path)
		}
		cached, size, loaded = data, actual, true
		return data, actual, nil
	}
}
