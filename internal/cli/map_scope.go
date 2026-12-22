package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/v2/dircuemap"
)

func newMapScopeCommand(opts *options) *cobra.Command {
	var q dircuemap.ScopeRequest
	cmd := &cobra.Command{Use: "scope [path]", Short: "Select resolution units by subtree, solution, or changed Git inputs", Args: cobra.MaximumNArgs(1),
		Example: "  " + opts.displayName + " map scope --subtree src/app .\n  " + opts.displayName + " map scope --solution App.slnx .\n  " + opts.displayName + " map scope --base v1 --head HEAD .",
		RunE: func(cmd *cobra.Command, args []string) error {
			root := "."
			if len(args) > 0 {
				root = args[0]
			}
			for _, name := range []string{"breakdown", "strategies"} {
				if cmd.Flags().Changed(name) {
					return fmt.Errorf("--%s does not apply to scoped inputs", name)
				}
			}
			o := dircuemap.Options{Source: opts.source, Tree: opts.tree, Workers: opts.workers, MaxFiles: opts.maxTreeSize, MaxFileBytes: opts.maxFileBytes, ErrorPolicy: opts.onError}
			if cmd.Flags().Changed("rev") {
				o.Revision = opts.revision
			}
			for _, name := range []string{"base", "head", "subtree", "solution", "rev", "tree"} {
				if cmd.Flags().Changed(name) && cmd.Flags().Lookup(name).Value.String() == "" {
					return fmt.Errorf("--%s requires a value", name)
				}
			}
			r, err := dircuemap.Scope(cmd.Context(), root, o, q)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(r)
		}}
	cmd.Flags().StringVar(&q.Subtree, "subtree", "", "Root-relative directory to select with surrounding input context")
	cmd.Flags().StringVar(&q.Solution, "solution", "", "Root-relative .sln, .slnx or .slnf file")
	cmd.Flags().StringVar(&q.Base, "base", "", "Git base revision for changed inputs")
	cmd.Flags().StringVar(&q.Head, "head", "", "Git head revision for changed inputs")
	return cmd
}
