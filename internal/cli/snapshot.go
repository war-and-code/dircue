package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/v2/dircuemap"
)

func newSnapshotCommand(opts *options) *cobra.Command {
	var q dircuemap.SnapshotOptions
	var structural dircuemap.StructuralOptions
	var summarize bool
	var sharedBytes int64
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
			for _, name := range []string{"tree", "rev", "source", "on-error", "structural-worker", "digest", "metrics-scope"} {
				if cmd.Flags().Changed(name) && cmd.Flags().Lookup(name).Value.String() == "" {
					return fmt.Errorf("--%s requires a value", name)
				}
			}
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
			r, err := dircuemap.Snapshot(cmd.Context(), root, q)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(r)
		}}
	c.SetUsageFunc(inventoryUsage)
	f := c.Flags()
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
