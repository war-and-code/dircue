package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/declarations"
	"github.com/war-and-code/dircue/v2/internal/intentmap"
	"github.com/war-and-code/dircue/v2/internal/registries"
	"github.com/war-and-code/dircue/v2/internal/resolution"
	"github.com/war-and-code/dircue/v2/internal/scanner"
)

var mapPresetNames = []string{"balanced", "low-memory", "thorough"}

type mapSettingsFlags struct {
	Preset    string
	Overrides []string
	runtimeFlags
	EnforceLimits bool
	StrictLimits  bool
	CgroupParent  string
}

type mapEffectiveSetting struct {
	Name        string `json:"name"`
	Value       string `json:"value"`
	Unit        string `json:"unit"`
	Category    string `json:"category"`
	Origin      string `json:"origin"`
	Description string `json:"description"`
	Minimum     string `json:"minimum,omitempty"`
	Maximum     string `json:"maximum,omitempty"`
}

type mapSettingsReport struct {
	SchemaVersion string                `json:"schema_version"`
	Kind          string                `json:"kind"`
	Preset        string                `json:"preset"`
	Settings      []mapEffectiveSetting `json:"settings"`
	Notes         []string              `json:"notes"`
}

type resolvedMapSettings struct {
	RegistryLimitExplicit                       bool
	RegistryMaxConfigurations                   int
	DeclarationMaxDocuments                     int
	DeclarationMaxInputBytes                    int64
	Workers                                     int
	MaxFiles                                    int
	MaxFileBytes                                int64
	GitCacheBytes, GitSharedReadBytes           int64
	DigestScope                                 string // git, raw or off
	DigestFormat                                string
	DigestBytes                                 int64
	CPULimit                                    int
	CPUQuota                                    float64
	MemoryLimit                                 int64
	SummarizeTrees                              bool
	AttachmentRecordLimit                       int
	IntentObservations                          int // intentmap MaxObservations; 0 uses the intentmap package default
	ResolutionWork                              int
	ResolutionMaxFiles                          int
	ResolutionMaxBytes, ResolutionLockfileBytes int64
	Report                                      mapSettingsReport
}

func addMapSettingsFlags(command *cobra.Command, flags *mapSettingsFlags, name string) {
	command.Flags().StringVar(&flags.Preset, "preset", "balanced", "Resource preset: balanced, low-memory, or thorough")
	command.Flags().StringArrayVar(&flags.Overrides, "set", nil, "Override a map setting as NAME=VALUE (repeatable; see: "+name+" map settings --json)")
	flags.addRuntimeFlags(command)
}

type runtimeFlags struct {
	CPULimit    float64
	MemoryLimit string
}

func (flags *runtimeFlags) addRuntimeFlags(command *cobra.Command) {
	command.Flags().Float64Var(&flags.CPULimit, "cpu-limit", 0, "CPU budget in logical CPUs; 0 inherits the process setting")
	command.Flags().StringVar(&flags.MemoryLimit, "memory-limit", "0", "Cooperative Go memory limit in bytes or KiB/MiB/GiB; 0 inherits the process setting")
}

func (flags runtimeFlags) parse() (int64, error) {
	if !validCPUQuota(flags.CPULimit) {
		return 0, fmt.Errorf("CPU limit must be between 0 and 1024")
	}
	memory, err := parseMemoryLimit(flags.MemoryLimit)
	if err != nil {
		return 0, fmt.Errorf("--memory-limit: %w", err)
	}
	return memory, nil
}

func validCPUQuota(n float64) bool { return !math.Signbit(n) && n <= 1024 }

func resolveMapSettings(cmd *cobra.Command, opts *options, budgetFiles int, flags mapSettingsFlags) (resolvedMapSettings, error) {
	if !slices.Contains(mapPresetNames, flags.Preset) {
		return resolvedMapSettings{}, enumValueError("--preset", strings.Join(mapPresetNames, ", "), flags.Preset, mapPresetNames)
	}
	defaults := dircuemap.DefaultOptions()
	workers, maxFiles, maxFileBytes := defaults.Workers, defaults.MaxFiles, defaults.MaxFileBytes
	gitCacheBytes := defaults.GitCacheBytes
	gitSharedReadBytes := defaults.GitSharedReadBytes
	cpuQuota, memoryLimit := 0.0, int64(0)
	digestMode, digestFormat, digestBytes := defaults.DigestScope, defaults.DigestFormat, defaults.DigestBytes
	summarizeTrees := !defaults.DisableTreeSummary
	attachmentRecordLimit := defaultAttachmentRecordLimit
	intentObservations := 0 // 0 means use intentmap.DefaultMaxObservations
	declarationMaxDocuments := 0
	declarationMaxInputBytes := int64(0)
	registryMaxConfigurations := registries.MaxConfigurationsPerEcosystem
	resolutionWork := defaults.ResolutionWork
	resolutionMaxFiles, resolutionMaxBytes, resolutionLockfileBytes := defaults.ResolutionMaxFiles, defaults.ResolutionMaxBytes, defaults.ResolutionLockfileBytes
	origins := map[string]string{"workers": "default", "inventory.files": "default", "content.file_bytes": "default", "git.object_cache_bytes": "default", "git.shared_read_bytes": "default", "runtime.cpu": "inherited", "runtime.memory_bytes": "inherited", "source.digest": "default", "source.digest_format": "default", "source.digest_bytes": "default", "content.summarize_trees": "default", "attachment.record_limit": "default", "content.intent_observations": "default", "declarations.documents": "default", "declarations.input_bytes": "default", "registries.max_configurations": "default", "resolution.work": "default", "resolution.max_files": "default", "resolution.max_bytes": "default", "resolution.lockfile_bytes": "default"}
	switch flags.Preset {
	case "low-memory":
		workers, origins["workers"] = 2, "preset:low-memory"
		gitSharedReadBytes, origins["git.shared_read_bytes"] = 1<<20, "preset:low-memory"
		gitCacheBytes, origins["git.object_cache_bytes"] = 8<<20, "preset:low-memory"
		maxFileBytes, origins["content.file_bytes"] = 512<<10, "preset:low-memory"
		intentObservations, origins["content.intent_observations"] = 2048, "preset:low-memory"
	case "thorough":
		maxFiles, origins["inventory.files"] = 250000, "preset:thorough"
		intentObservations, origins["content.intent_observations"] = 16384, "preset:thorough"
	}
	for _, override := range flags.Overrides {
		name, value, ok := strings.Cut(override, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || name == "" || value == "" {
			return resolvedMapSettings{}, fmt.Errorf("--set requires NAME=VALUE; see: %s map settings --json", opts.displayName)
		}
		switch name {
		case "workers":
			parsed, err := parseMapSettingInt(name, value, 0, 1024)
			if err != nil {
				return resolvedMapSettings{}, err
			}
			workers = parsed
		case "inventory.files":
			parsed, err := parseMapSettingInt(name, value, 1, 10000000)
			if err != nil {
				return resolvedMapSettings{}, err
			}
			maxFiles = parsed
		case "content.file_bytes":
			parsed, err := strconv.ParseInt(value, 10, 64)
			if err != nil || parsed < 0 || parsed == math.MaxInt64 {
				return resolvedMapSettings{}, fmt.Errorf("--set %s requires an integer between 0 and %d", name, int64(math.MaxInt64-1))
			}
			maxFileBytes = parsed
		case "git.shared_read_bytes":
			parsed, err := parseByteSize(value)
			if err != nil || parsed > 64<<20 {
				return resolvedMapSettings{}, fmt.Errorf("--set %s requires 0 to 64MiB", name)
			}
			gitSharedReadBytes = parsed
		case "git.object_cache_bytes":
			parsed, err := parseMemoryLimit(value)
			if err != nil || parsed == 0 || parsed > 2<<30 {
				return resolvedMapSettings{}, fmt.Errorf("--set %s requires 1MiB to 2GiB", name)
			}
			gitCacheBytes = parsed
		case "runtime.cpu":
			parsed, err := strconv.ParseFloat(value, 64)
			if err != nil || !validCPUQuota(parsed) {
				return resolvedMapSettings{}, fmt.Errorf("--set runtime.cpu requires a number between 0 and 1024")
			}
			cpuQuota = parsed
		case "runtime.memory_bytes":
			parsed, err := parseMemoryLimit(value)
			if err != nil {
				return resolvedMapSettings{}, fmt.Errorf("--set %s: %w", name, err)
			}
			memoryLimit = parsed
		case "source.digest":
			if !slices.Contains([]string{"git", "raw", "off"}, value) {
				return resolvedMapSettings{}, enumValueError("--set source.digest", "git, raw, or off", value, []string{"git", "raw", "off"})
			}
			digestMode = value
		case "source.digest_format":
			if !slices.Contains([]string{"sha1", "sha256"}, value) {
				return resolvedMapSettings{}, enumValueError("--set source.digest_format", "sha1 or sha256", value, []string{"sha1", "sha256"})
			}
			digestFormat = value
		case "source.digest_bytes":
			parsed, err := parseMemoryLimit(value)
			if err != nil {
				return resolvedMapSettings{}, fmt.Errorf("--set %s requires 0 (no limit) or a byte size: %w", name, err)
			}
			digestBytes = parsed
		case "content.summarize_trees":
			if !slices.Contains([]string{"on", "off"}, value) {
				return resolvedMapSettings{}, enumValueError("--set content.summarize_trees", "on or off", value, []string{"on", "off"})
			}
			summarizeTrees = value == "on"
		case "attachment.record_limit":
			parsed, err := parseMapSettingInt(name, value, 1, 10000000)
			if err != nil {
				return resolvedMapSettings{}, err
			}
			attachmentRecordLimit = parsed
		case "content.intent_observations":
			parsed, err := parseMapSettingInt(name, value, 0, intentmap.MaxObservations)
			if err != nil {
				return resolvedMapSettings{}, err
			}
			intentObservations = parsed
		case "declarations.documents":
			parsed, err := parseMapSettingInt(name, value, 0, declarations.MaxConfigurableDocuments)
			if err != nil {
				return resolvedMapSettings{}, err
			}
			declarationMaxDocuments = parsed
		case "declarations.input_bytes":
			parsed, err := parseByteSize(value)
			if err != nil || parsed < 0 || parsed > declarations.MaxConfigurableInputBytes {
				return resolvedMapSettings{}, fmt.Errorf("invalid declaration input budget")
			}
			declarationMaxInputBytes = parsed
		case "registries.max_configurations":
			parsed, err := parseMapSettingInt(name, value, 1, registries.MaxConfigurableConfigurations)
			if err != nil {
				return resolvedMapSettings{}, err
			}
			registryMaxConfigurations = parsed
		case "resolution.max_files":
			parsed, err := parseMapSettingInt(name, value, 1, resolution.MaxAdapterFiles)
			if err != nil {
				return resolvedMapSettings{}, err
			}
			resolutionMaxFiles = parsed
		case "resolution.max_bytes", "resolution.lockfile_bytes":
			maximum := int64(resolution.MaxAdapterBytes)
			if name == "resolution.lockfile_bytes" {
				maximum = resolution.MaxLockfileBytes
			}
			parsed, err := parseByteSize(value)
			if err != nil || parsed < 1 || parsed > maximum {
				return resolvedMapSettings{}, fmt.Errorf("--set %s requires 1 to %d bytes (optional KiB, MiB, or GiB suffix)", name, maximum)
			}
			if name == "resolution.max_bytes" {
				resolutionMaxBytes = parsed
			} else {
				resolutionLockfileBytes = parsed
			}
		case "resolution.work":
			parsed, err := parseMapSettingInt(name, value, 1, resolution.MaxWork)
			if err != nil {
				return resolvedMapSettings{}, err
			}
			resolutionWork = parsed
		default:
			for _, fixed := range fixedMapSettings() {
				if name == fixed.Name {
					return resolvedMapSettings{}, fmt.Errorf("map setting %q is a fixed bound and cannot be overridden", diagnosticValue(name))
				}
			}
			return resolvedMapSettings{}, fmt.Errorf("unknown map setting %q; supported settings: declarations.documents, declarations.input_bytes, registries.max_configurations, workers, inventory.files, content.file_bytes, git.object_cache_bytes, git.shared_read_bytes, runtime.cpu, runtime.memory_bytes, source.digest, source.digest_format, source.digest_bytes, content.summarize_trees, attachment.record_limit, content.intent_observations, resolution.work, resolution.max_files, resolution.max_bytes, resolution.lockfile_bytes", diagnosticValue(name))
		}
		origins[name] = "--set"
	}
	// Named flags are the most explicit spelling and therefore win over both a
	// preset and --set. This precedence is also reported in origin.
	if cmd.Flags().Changed("workers") {
		workers, origins["workers"] = opts.workers, "--workers"
	}
	if cmd.Flags().Changed("tree-size") {
		maxFiles, origins["inventory.files"] = opts.maxTreeSize, "--tree-size"
	}
	if cmd.Flags().Changed("budget-files") {
		maxFiles, origins["inventory.files"] = budgetFiles, "--budget-files"
	}
	if cmd.Flags().Changed("max-file-bytes") {
		maxFileBytes, origins["content.file_bytes"] = opts.maxFileBytes, "--max-file-bytes"
	}
	parsedMemory, err := flags.runtimeFlags.parse()
	if err != nil {
		return resolvedMapSettings{}, err
	}
	if cmd.Flags().Changed("cpu-limit") {
		cpuQuota, origins["runtime.cpu"] = flags.CPULimit, "--cpu-limit"
	}
	if cmd.Flags().Changed("memory-limit") {
		memoryLimit, origins["runtime.memory_bytes"] = parsedMemory, "--memory-limit"
	}
	if workers < 0 || workers > 1024 {
		return resolvedMapSettings{}, fmt.Errorf("workers must be between 0 and 1024")
	}
	if maxFiles < 1 || maxFiles > 10000000 {
		return resolvedMapSettings{}, fmt.Errorf("inventory file limit must be between 1 and 10000000")
	}
	if maxFileBytes < 0 || maxFileBytes == math.MaxInt64 {
		return resolvedMapSettings{}, fmt.Errorf("content file byte limit must be between 0 and %d", int64(math.MaxInt64-1))
	}
	settings := []mapEffectiveSetting{
		{Name: "workers", Value: strconv.Itoa(workers), Unit: "workers", Category: "performance-only", Origin: origins["workers"], Description: "Concurrent file workers; 0 selects min(GOMAXPROCS, 16).", Minimum: "0", Maximum: "1024"},
		{Name: "git.object_cache_bytes", Value: strconv.FormatInt(gitCacheBytes, 10), Unit: "bytes", Category: "performance-only", Origin: origins["git.object_cache_bytes"], Description: "Retained decoded Git object cache; lower values may save memory and cost extra object reads.", Minimum: "1048576", Maximum: "2147483648"},
		{Name: "git.shared_read_bytes", Value: strconv.FormatInt(gitSharedReadBytes, 10), Unit: "bytes", Category: "performance-only", Origin: origins["git.shared_read_bytes"], Description: "Maximum complete Git blob bytes retained for reuse by format and other deferred consumers. Zero disables sharing.", Minimum: "0", Maximum: "67108864"},
		{Name: "inventory.files", Value: strconv.Itoa(maxFiles), Unit: "entries", Category: "coverage-affecting", Origin: origins["inventory.files"], Description: "Maximum selected-source entries inventoried before partial coverage.", Minimum: "1", Maximum: "10000000"},
		{Name: "content.file_bytes", Value: strconv.FormatInt(maxFileBytes, 10), Unit: "bytes", Category: "coverage-affecting", Origin: origins["content.file_bytes"], Description: "Skip larger files with explicit partial coverage; 0 disables this optional limit.", Minimum: "0", Maximum: strconv.FormatInt(math.MaxInt64-1, 10)},
		{Name: "runtime.cpu", Value: strconv.FormatFloat(cpuQuota, 'g', -1, 64), Unit: "logical CPUs", Category: "performance-only", Origin: origins["runtime.cpu"], Description: "Fractional CPUs round up for GOMAXPROCS. Zero inherits the process setting.", Minimum: "0", Maximum: "1024"},
		{Name: "runtime.memory_bytes", Value: strconv.FormatInt(memoryLimit, 10), Unit: "bytes", Category: "performance-only", Origin: origins["runtime.memory_bytes"], Description: "Cooperative Go-managed memory target scoped to this command; 0 inherits the process setting and nonzero values must be at least 1048576.", Minimum: "0", Maximum: "9223372036854775807"},
		{Name: "source.digest", Value: digestMode, Unit: "mode", Category: "coverage-affecting", Origin: origins["source.digest"], Description: "Directory content identity: git computes the Git-compatible tree ID (ignore rules and line-ending normalization applied), raw hashes every entry byte for byte, off skips it and leaves source binding unknown. Git sources always use their selected tree."},
		{Name: "source.digest_format", Value: digestFormat, Unit: "object format", Category: "coverage-affecting", Origin: origins["source.digest_format"], Description: "Git object format for the directory tree ID: sha1 or sha256."},
		{Name: "source.digest_bytes", Value: strconv.FormatInt(digestBytes, 10), Unit: "bytes", Category: "coverage-affecting", Origin: origins["source.digest_bytes"], Description: "Maximum content bytes hashed for the directory tree ID; above it the digest is omitted and source binding stays unknown. 0 disables the limit.", Minimum: "0"},
		{Name: "content.summarize_trees", Value: func() string {
			if summarizeTrees {
				return "on"
			}
			return "off"
		}(), Unit: "flag", Category: "coverage-affecting", Origin: origins["content.summarize_trees"], Description: "Recognize and summarize environment and build-output trees (node_modules, virtualenvs, Rust target/, .gradle, etc.) rather than walking them; on by default in directory mode. Off disables summarization and counts their contents in the language inventory."},
		{Name: "classification.prefix_bytes", Value: strconv.FormatInt(scanner.ClassificationBytes, 10), Unit: "bytes", Category: "conformance-locked", Origin: "fixed:linguist-parity", Description: "Fixed classifier input window. Changing this value can change language results and invalidates the current Linguist conformance claim.", Minimum: strconv.FormatInt(scanner.ClassificationBytes, 10), Maximum: strconv.FormatInt(scanner.ClassificationBytes, 10)},
		{Name: "attachment.record_limit", Value: strconv.Itoa(attachmentRecordLimit), Unit: "records", Category: "coverage-affecting", Origin: origins["attachment.record_limit"], Description: "Maximum combined records (artifacts, locations, relationships, components, occurrences, endpoints, results) per attached report before coverage degrades to partial with reason attachment_record_limit_reached. Reports exceeding this limit are still recorded in the coverage ledger; they do not cause map to exit non-zero.", Minimum: "1", Maximum: "10000000"},
		{Name: "content.intent_observations", Value: strconv.Itoa(intentObservations), Unit: "observations", Category: "coverage-affecting", Origin: origins["content.intent_observations"], Description: "Maximum retained interface and capability observations from static intent analysis; 0 uses the built-in default (4096). Raise for large repos where many entry points are expected; lower to reduce memory pressure.", Minimum: "0", Maximum: strconv.Itoa(intentmap.MaxObservations)},
		{Name: "resolution.max_files", Value: strconv.Itoa(resolutionMaxFiles), Unit: "files", Category: "coverage-affecting", Origin: origins["resolution.max_files"], Description: "Maximum selected files per non-Maven adapter family; npm, Yarn, pnpm and Bun share one family. Flyway and Liquibase share another.", Minimum: "1", Maximum: strconv.Itoa(resolution.MaxAdapterFiles)},
		{Name: "resolution.max_bytes", Value: strconv.FormatInt(resolutionMaxBytes, 10), Unit: "bytes", Category: "coverage-affecting", Origin: origins["resolution.max_bytes"], Description: "Maximum retained manifest bytes per non-Maven adapter family, excluding lockfiles; npm, Yarn, pnpm and Bun share one family. Flyway and Liquibase share another.", Minimum: "1", Maximum: strconv.Itoa(resolution.MaxAdapterBytes)},
		{Name: "resolution.lockfile_bytes", Value: strconv.FormatInt(resolutionLockfileBytes, 10), Unit: "bytes", Category: "coverage-affecting", Origin: origins["resolution.lockfile_bytes"], Description: "Maximum size of each selected non-Maven lockfile.", Minimum: "1", Maximum: strconv.Itoa(resolution.MaxLockfileBytes)},
		{Name: "resolution.work", Value: strconv.Itoa(resolutionWork), Unit: "traversal steps", Category: "coverage-affecting", Origin: origins["resolution.work"], Description: "Maximum dependency input traversal steps when --resolution-units is enabled; reaching the limit qualifies incomplete results.", Minimum: "1", Maximum: strconv.Itoa(resolution.MaxWork)},
	}
	if declarationMaxDocuments != 0 || declarationMaxInputBytes != 0 {
		if declarationMaxDocuments == 0 {
			declarationMaxDocuments = declarations.MaxDocuments
		}
		if declarationMaxInputBytes == 0 {
			declarationMaxInputBytes = declarations.MaxInputBytes
		}
	}
	settings = append(settings, mapEffectiveSetting{Name: "registries.max_configurations", Value: strconv.Itoa(registryMaxConfigurations), Unit: "files per ecosystem", Category: "coverage-affecting", Origin: origins["registries.max_configurations"], Description: "Maximum selected registry configuration files per ecosystem.", Minimum: "1", Maximum: strconv.Itoa(registries.MaxConfigurableConfigurations)})
	settings = append(settings,
		mapEffectiveSetting{Name: "declarations.documents", Value: strconv.Itoa(declarationMaxDocuments), Unit: "files per ecosystem", Category: "coverage-affecting", Origin: origins["declarations.documents"], Description: "Set a per-ecosystem manifest limit; zero for both declaration limits retains the historical shared budget.", Minimum: "0", Maximum: strconv.Itoa(declarations.MaxConfigurableDocuments)},
		mapEffectiveSetting{Name: "declarations.input_bytes", Value: strconv.FormatInt(declarationMaxInputBytes, 10), Unit: "bytes per ecosystem", Category: "coverage-affecting", Origin: origins["declarations.input_bytes"], Description: "Set a per-ecosystem manifest input limit; zero for both declaration limits retains the historical shared budget.", Minimum: "0", Maximum: strconv.FormatInt(declarations.MaxConfigurableInputBytes, 10)})
	settings = append(settings, fixedMapSettings()...)
	return resolvedMapSettings{
		RegistryLimitExplicit:     origins["registries.max_configurations"] != "default",
		DeclarationMaxDocuments:   declarationMaxDocuments,
		DeclarationMaxInputBytes:  declarationMaxInputBytes,
		RegistryMaxConfigurations: registryMaxConfigurations,
		Workers:                   workers,
		MaxFiles:                  maxFiles,
		MaxFileBytes:              maxFileBytes,
		GitCacheBytes:             gitCacheBytes,
		GitSharedReadBytes:        gitSharedReadBytes,
		DigestScope:               digestMode,
		DigestFormat:              digestFormat,
		DigestBytes:               digestBytes,
		CPULimit:                  int(math.Ceil(cpuQuota)),
		CPUQuota:                  cpuQuota,
		MemoryLimit:               memoryLimit,
		SummarizeTrees:            summarizeTrees,
		AttachmentRecordLimit:     attachmentRecordLimit,
		IntentObservations:        intentObservations,
		ResolutionWork:            resolutionWork,
		ResolutionMaxFiles:        resolutionMaxFiles,
		ResolutionMaxBytes:        resolutionMaxBytes,
		ResolutionLockfileBytes:   resolutionLockfileBytes,
		Report: mapSettingsReport{
			SchemaVersion: "1.0.0", Kind: "map_settings", Preset: flags.Preset, Settings: settings,
			Notes: []string{
				"balanced is the default preset; it suits most repositories and serves as the reference for answer-stability guarantees",
				"low-memory reduces workers, Git object cache, per-file content reads (512 KiB cap), and retained intent observations; these coverage-affecting limits may omit interface and capability evidence, with omissions reported",
				"low-memory is a measured relative preference, not an RSS guarantee or hard memory ceiling",
				"thorough raises the inventory file limit and retains 4x more intent observations; it may produce more interface answers than balanced on large monorepos",
				"GOMEMLIMIT is a cooperative Go runtime limit inherited from the process environment; it is not a hard process or native-worker limit",
				"--cpu-limit and --memory-limit set cooperative runtime controls by default. Explicit OS enforcement requires a delegated Linux cgroup and is checked only during a map run",
				"source.digest reads every in-scope directory file once more to compute its Git-compatible tree ID; set it to off for metadata-only runs",
				"content.summarize_trees only applies to directory-mode maps; Git-mode maps always scan committed content",
			},
		}}, nil
}

// defaultAttachmentRecordLimit is the per-attachment record cap. Attachments
// with more combined records degrade to partial coverage with a named reason
// rather than exiting non-zero.
const defaultAttachmentRecordLimit = 100_000

func parseByteSize(value string) (int64, error) {
	value = strings.TrimSpace(value)
	units := []struct {
		suffix string
		factor int64
	}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}, {"B", 1}}
	factor := int64(1)
	for _, unit := range units {
		if strings.HasSuffix(value, unit.suffix) {
			value = strings.TrimSpace(strings.TrimSuffix(value, unit.suffix))
			factor = unit.factor
			break
		}
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed < 0 || parsed > (1<<63-1)/factor {
		return 0, fmt.Errorf("requires zero or a positive integer in bytes or with a KiB, MiB, or GiB suffix")
	}
	return parsed * factor, nil
}

func parseMemoryLimit(value string) (int64, error) {
	bytes, err := parseByteSize(value)
	if err != nil {
		return 0, err
	}
	if bytes > 0 && bytes < 1<<20 {
		return 0, fmt.Errorf("requires zero or at least 1MiB (1048576 bytes)")
	}
	return bytes, nil
}

func parseMapSettingInt(name, value string, minimum, maximum int) (int, error) {
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < minimum || parsed > maximum {
		return 0, fmt.Errorf("--set %s requires an integer between %d and %d", name, minimum, maximum)
	}
	return parsed, nil
}

func newMapSettingsCommand(opts *options) *cobra.Command {
	var flags mapSettingsFlags
	command := &cobra.Command{
		Use:     "settings",
		Short:   "Show effective map resource settings",
		Long:    "Resolve a map preset and fine-grained overrides without scanning. Categories distinguish answer-preserving execution controls from coverage-affecting limits. No preset claims a hard memory or CPU ceiling.",
		Example: "  " + opts.displayName + " map settings --preset low-memory\n  " + opts.displayName + " map settings --set workers=8 --set git.object_cache_bytes=128MiB --json\n  " + opts.displayName + " map settings --cpu-limit 2 --memory-limit 512MiB --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			for _, flag := range analysisFlagNames {
				if cmd.Flags().Changed(flag) {
					return fmt.Errorf("--%s does not apply to settings introspection; use --set NAME=VALUE", flag)
				}
			}
			resolved, err := resolveMapSettings(cmd, &options{}, scanner.DefaultMaxTreeSize, flags)
			if err != nil {
				return err
			}
			if opts.json {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(resolved.Report)
			}
			return writeMapSettings(cmd.OutOrStdout(), resolved.Report)
		},
	}
	addMapSettingsFlags(command, &flags, opts.displayName)
	setSavedReportHelp(command)
	return command
}

func writeMapSettings(out io.Writer, report mapSettingsReport) error {
	if _, err := fmt.Fprintf(out, "Map settings (%s preset)\n", report.Preset); err != nil {
		return err
	}
	for _, setting := range report.Settings {
		if _, err := fmt.Fprintf(out, "%-20s %-10s %-18s %s\n", setting.Name, setting.Value, setting.Category, setting.Origin); err != nil {
			return err
		}
	}
	for _, note := range report.Notes {
		if _, err := fmt.Fprintln(out, "Note: "+note); err != nil {
			return err
		}
	}
	return nil
}
