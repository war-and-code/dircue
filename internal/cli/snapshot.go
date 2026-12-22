package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/dircuemap"
)

func newSnapshotCommand(opts *options) *cobra.Command {
	var q dircuemap.SnapshotOptions
	var worker string
	c := &cobra.Command{Use: "snapshot [path]", Args: pathArgs, Short: "Produce a versioned repository profile and graph from a shared scan",
		Long:    "Write one JSON snapshot. Languages, declarations, discovery, formats, registries, environments and the map share a selected source. Additional observers are opt-in. Inspect each section's coverage before treating missing evidence as absence.",
		Example: "  " + opts.displayName + " snapshot --assessment --resolution-units --content .\n  " + opts.displayName + " snapshot --source git --rev HEAD --metrics --shapes --suppress-names .",
		RunE: func(cmd *cobra.Command, args []string) error {
			root := "."
			if len(args) > 0 {
				root = args[0]
			}
			for _, name := range []string{"breakdown", "strategies"} {
				if cmd.Flags().Changed(name) {
					return fmt.Errorf("--%s does not apply to snapshot", name)
				}
			}
			for _, name := range []string{"tree", "rev", "structural-worker", "digest"} {
				if cmd.Flags().Changed(name) && cmd.Flags().Lookup(name).Value.String() == "" {
					return fmt.Errorf("--%s requires a value", name)
				}
			}
			q.Map.Source = opts.source
			q.Map.Tree = opts.tree
			if cmd.Flags().Changed("rev") {
				q.Map.Revision = opts.revision
			}
			q.Map.Workers = opts.workers
			q.Map.MaxFiles = opts.maxTreeSize
			q.Map.MaxFileBytes = opts.maxFileBytes
			q.Map.ErrorPolicy = opts.onError
			if worker != "" {
				q.Structure = &dircuemap.StructuralOptions{Worker: worker}
			}
			r, err := dircuemap.Snapshot(cmd.Context(), root, q)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(r)
		}}
	f := c.Flags()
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
	f.StringVar(&worker, "structural-worker", "", "Run a trusted local structural worker selected explicitly by path")
	return c
}
