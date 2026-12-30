package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/reportdiff"
)

func newSnapshotCommand(opts *options) *cobra.Command {
	var q dircuemap.SnapshotOptions
	var inventory bool
	var limits dircuemap.TargetLimits
	var contextFile string
	var structural dircuemap.StructuralOptions
	var summarize bool
	var sharedBytes int64
	var budgets runtimeFlags
	c := &cobra.Command{Use: "snapshot [path]", Args: pathArgs, Short: "Produce a versioned repository profile and graph from a shared scan",
		Long:    "Write one JSON snapshot. Languages, declarations, discovery, formats, registries, environments and the map share a selected source. Additional observers are opt-in. Inspect each section's coverage before treating missing evidence as absence.",
		Example: "  " + opts.displayName + " snapshot --assessment --resolution-units --content .\n  " + opts.displayName + " snapshot --source git --rev HEAD --metrics --shapes --suppress-names .",
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("json") && !opts.json {
				return fmt.Errorf("snapshot emits JSON only")
			}
			root := "."
			if len(args) > 0 {
				root = args[0]
			}
			for _, name := range languageOutputFlags {
				if cmd.Flags().Changed(name) {
					return fmt.Errorf("--%s does not apply to snapshot", name)
				}
			}
			for _, name := range []string{"tree", "rev", "source", "on-error", "structural-worker", "digest", "metrics-scope", "context-file", "selection-sha256", "cache"} {
				if cmd.Flags().Changed(name) && cmd.Flags().Lookup(name).Value.String() == "" {
					return fmt.Errorf("--%s requires a value", name)
				}
			}
			runtimeBudget, err := budgets.parse()
			if err != nil {
				return err
			}
			defer runtimeBudget.apply()()
			q.Map.Source = opts.source
			q.Map.Tree = opts.tree
			if cmd.Flags().Changed("rev") {
				q.Map.Revision = opts.revision
			}
			q.Map.DisableTreeSummary = !summarize
			if sharedBytes < 0 {
				return fmt.Errorf("--git-shared-read-bytes cannot be negative")
			}
			q.Map.GitSharedReadBytes = sharedBytes
			if sharedBytes == 0 {
				q.Map.GitSharedReadBytes = -1
			}
			q.Map.Workers = opts.workers
			q.Map.MaxFiles = opts.maxTreeSize
			q.Map.MaxFileBytes = opts.maxFileBytes
			q.Map.ErrorPolicy = opts.onError
			if structural.Worker != "" {
				q.Structure = &structural
			}
			for _, name := range []string{"functions", "hotspots", "structural-max-file-bytes", "structural-timeout"} {
				if cmd.Flags().Changed(name) && q.Structure == nil {
					return fmt.Errorf("--%s requires --structural-worker", name)
				}
			}
			if cmd.Flags().Changed("metrics-max-file-bytes") && !q.Metrics {
				return fmt.Errorf("--metrics-max-file-bytes requires --metrics")
			}
			if cmd.Flags().Changed("tree-size") && q.Map.MaxFiles < 1 {
				return fmt.Errorf("--tree-size must be positive")
			}
			if cmd.Flags().Changed("structural-timeout") && structural.Timeout <= 0 {
				return fmt.Errorf("--structural-timeout must be positive")
			}
			if inventory {
				q.Targets = &limits
			} else {
				for _, name := range []string{"target-rows", "target-hash-bytes", "target-inspection-bytes", "target-inspection-files", "target-file-bytes", "target-output-bytes"} {
					if cmd.Flags().Changed(name) {
						return fmt.Errorf("--%s requires --targets", name)
					}
				}
			}
			if contextFile != "" {
				contexts, err := readGenerationContexts(contextFile)
				if err != nil {
					return err
				}
				q.Contexts = contexts
			}
			r, err := dircuemap.Snapshot(cmd.Context(), root, q)
			if err != nil {
				return err
			}
			return writeSnapshot(cmd.OutOrStdout(), cmd.ErrOrStderr(), r)
		}}
	c.SetUsageFunc(inventoryUsage)
	budgets.addRuntimeFlags(c)
	f := c.Flags()
	f.StringVar(&q.Map.CacheDir, "cache", "", "Opt-in fact cache directory outside the source")
	f.BoolVar(&inventory, "targets", false, "Inventory compiled files, archives, container inputs and manifests. Enables resolution units")
	f.IntVar(&limits.Rows, "target-rows", 0, "Maximum inventory entries (0 selects the default)")
	f.Int64Var(&limits.HashBytes, "target-hash-bytes", 0, "Total bytes for target digests (0 selects the default)")
	f.Int64Var(&limits.InspectionBytes, "target-inspection-bytes", 0, "Total bytes for artifact metadata inspection (0 selects the default)")
	f.IntVar(&limits.InspectionFiles, "target-inspection-files", 0, "Maximum archives, compiled artifacts and executables inspected for metadata (0 selects the default)")
	f.Int64Var(&limits.FileBytes, "target-file-bytes", 0, "Maximum bytes read per target (0 selects the default)")
	f.IntVar(&limits.OutputBytes, "target-output-bytes", 0, "Maximum encoded inventory bytes (0 selects the default)")
	f.StringVar(&q.ScopeSHA256, "selection-sha256", "", "Optional caller SHA-256 of selection scope, independent of source revision")
	f.StringVar(&contextFile, "context-file", "", "Read an explicit JSON array of scoped unit, member or target context digests")
	f.BoolVar(&summarize, "summarize-trees", true, "Summarize recognized environment and build-output directories (use --summarize-trees=false for individual files)")
	f.Int64Var(&sharedBytes, "git-shared-read-bytes", dircuemap.DefaultOptions().GitSharedReadBytes, "Maximum Git bytes shared with deferred observers (0 disables sharing)")
	f.BoolVar(&q.Projects, "projects", false, "Include project declarations and relationships")
	f.BoolVar(&q.Metrics, "metrics", false, "Count source lines and code metrics")
	f.BoolVar(&q.Lockfiles, "lockfiles", false, "Inspect selected lockfiles")
	f.BoolVar(&q.Assessment, "assessment", false, "Aggregate repository evidence, including lockfiles")
	f.BoolVar(&q.Map.ResolutionUnits, "resolution-units", false, "Include local resolution inputs and fingerprints")
	f.StringArrayVar(&q.Map.NamespacePatterns, "namespace", nil, "Match package namespace declarations (repeatable)")
	f.StringVar(&q.Map.DigestScope, "digest", "off", "Optional directory digest (off, git, raw). Hashing adds a directory read")
	f.BoolVar(&q.Content, "content", false, "Include selected file populations and heavy directories")
	f.BoolVar(&q.Shapes, "shapes", false, "Inspect JSON Lines and XML shapes, implies content")
	f.BoolVar(&q.SuppressNames, "suppress-names", false, "Withhold field names from shape observations")
	f.BoolVar(&q.Artifacts, "artifacts", false, "Read selected artifact metadata, implies content")
	f.StringVar(&q.MetricsScope, "metrics-scope", "", "Metrics population (source or text)")
	f.Int64Var(&q.MetricsMaxFileBytes, "metrics-max-file-bytes", 0, "Per-file metrics limit in bytes (0 selects the default)")
	f.BoolVar(&q.IncludeFiles, "files", false, "Include file-level metrics or structural evidence")
	f.BoolVar(&q.NPMWorkspaceLocks, "npm-workspace-locks", false, "Compare npm workspace members with the nearest selected lockfile")
	f.IntVar(&q.LockfilesPerEcosystem, "lockfiles-per-ecosystem", 0, "Maximum inspected lockfiles per ecosystem")
	f.Int64Var(&q.LockfileBytes, "lockfile-bytes", 0, "Maximum inspected bytes per lockfile")
	f.Int64Var(&q.LockfileInputBytes, "lockfile-input-bytes", 0, "Maximum lockfile bytes per ecosystem")
	f.IntVar(&q.Map.DeclarationMaxDocuments, "declarations-per-ecosystem", 0, "Maximum manifest documents per ecosystem")
	f.Int64Var(&q.Map.DeclarationMaxInputBytes, "declaration-input-bytes", 0, "Maximum manifest bytes per ecosystem")
	f.IntVar(&q.Map.RegistryMaxConfigurations, "registry-configurations-per-ecosystem", 0, "Maximum registry configurations per ecosystem")
	f.BoolVar(&structural.Functions, "functions", false, "Include function evidence from the selected worker")
	f.BoolVar(&structural.Hotspots, "hotspots", false, "Include structural hotspots")
	f.Int64Var(&structural.MaxFileBytes, "structural-max-file-bytes", 0, "Maximum structural input bytes per file")
	f.DurationVar(&structural.Timeout, "structural-timeout", 0, "Timeout per structural worker request")
	f.StringVar(&structural.Worker, "structural-worker", "", "Run a trusted local structural worker selected explicitly by path")
	return c
}

func readGenerationContexts(name string) ([]dircuemap.GenerationContext, error) {
	f, err := openInputFile(name, "snapshot contexts")
	if err != nil {
		return nil, fmt.Errorf("cannot open snapshot context file")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > dircuemap.MaxContextBytes {
		return nil, fmt.Errorf("snapshot contexts require a regular file up to 1 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(f, dircuemap.MaxContextBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read snapshot contexts")
	}
	return dircuemap.ParseGenerationContexts(data)
}

// Count the compact encoding (including its LF) as it goes to stdout.
// json.Marshal would copy the entire encoded snapshot for this check.
func writeSnapshot(out, diagnostics io.Writer, report any) error {
	size := snapshotSize{nodes: 1}
	if err := json.NewEncoder(io.MultiWriter(out, &size)).Encode(report); err != nil {
		return err
	}
	if size.bytes > reportdiff.MaxInputBytes {
		fmt.Fprintln(diagnostics, "warning: compare and reconcile cannot read this snapshot:", reportdiff.ErrByteLimit)
	}
	if size.nodes > reportdiff.MaxJSONNodes {
		fmt.Fprintln(diagnostics, "warning: compare and reconcile cannot read this snapshot:", reportdiff.ErrNodeLimit)
	}
	return nil
}

type snapshotSize struct {
	bytes, nodes            int
	quoted, escaped, opened bool
}

// Each nonempty container starts one child and each comma starts another.
// Only values count in reportdiff.DecodeJSON. Keep quote and container state
// across writes so an escape or an empty array can straddle two chunks.
func (s *snapshotSize) Write(data []byte) (int, error) {
	s.bytes += len(data)
	// A complete single write ending in the encoder's LF has at most
	// one value per byte. Small snapshots need no second pass.
	if s.bytes == len(data) && len(data) > 0 && len(data) <= reportdiff.MaxJSONNodes && data[len(data)-1] == '\n' {
		return len(data), nil
	}
	for _, c := range data {
		if s.nodes > reportdiff.MaxJSONNodes {
			break
		}
		if s.quoted {
			switch {
			case s.escaped:
				s.escaped = false
			case c == '\\':
				s.escaped = true
			case c == '"':
				s.quoted = false
			}
			continue
		}
		if s.opened && c != '}' && c != ']' || c == ',' {
			s.nodes++
		}
		s.opened = c == '{' || c == '['
		s.quoted = c == '"'
	}
	return len(data), nil
}
