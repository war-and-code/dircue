package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/maphooks"
	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/scanner"
)

func newMapScopeCommand(opts *options) *cobra.Command {
	var q dircuemap.ScopeRequest
	var flags mapSettingsFlags
	var budgetFiles int
	var namespaces []string
	cmd := &cobra.Command{
		Use:     "scope [path]",
		Short:   "Select resolution units by subtree, solution, or changed Git inputs",
		Long:    "Emit scoped JSON for observed resolution inputs, including shared ancestor configuration. Select one subtree, solution, or Git revision pair. Run at the repository root. A range requires a self-contained Git store and fails at the inventory entry limit. Whole-tree digest, attachment and intent settings do not apply. Inspect status and each side's reason_codes for incomplete evidence.",
		Args:    pathArgs,
		Example: "  " + opts.displayName + " map scope --subtree src/app .\n  " + opts.displayName + " map scope --solution App.slnx .\n  " + opts.displayName + " map scope --base v1 --head HEAD .",
		RunE: func(cmd *cobra.Command, args []string) error {
			root := "."
			if len(args) > 0 {
				root = args[0]
			}
			for _, name := range languageOutputFlags {
				if cmd.Flags().Changed(name) {
					return fmt.Errorf("--%s does not apply to scoped inputs", name)
				}
			}
			for _, name := range []string{"base", "head", "subtree", "solution", "rev", "tree", "source", "on-error"} {
				if cmd.Flags().Changed(name) && cmd.Flags().Lookup(name).Value.String() == "" {
					return fmt.Errorf("--%s requires a value", name)
				}
			}
			if cmd.Flags().Changed("budget-files") && cmd.Flags().Changed("tree-size") {
				return fmt.Errorf("--budget-files and --tree-size set the same inventory limit; choose one")
			}
			settings, err := resolveMapSettings(cmd, opts, budgetFiles, flags)
			if err != nil {
				return err
			}
			for _, setting := range settings.Report.Settings {
				if setting.Origin == "--set" && (strings.HasPrefix(setting.Name, "source.digest") || setting.Name == "attachment.record_limit" || setting.Name == "content.intent_observations") {
					return fmt.Errorf("--set %s does not apply to scoped inputs", setting.Name)
				}
			}
			revision := ""
			if cmd.Flags().Changed("rev") {
				revision = opts.revision
			}
			o := settings.buildOptions(opts, revision)
			o.NamespacePatterns = namespaces
			restore := applyMapRuntimeSettings(settings)
			defer restore()
			ctx := maphooks.With(cmd.Context(), &maphooks.Hooks{AfterScan: func(report *profile.Report) error {
				for _, w := range report.Warnings {
					if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s: %s (%s)\n", terminalValue(w.Path), terminalValue(w.Message), w.Code); err != nil {
						return err
					}
				}
				return nil
			}})
			r, err := dircuemap.Scope(ctx, root, o, q)
			if err != nil {
				return missingPathCommandHint(cmd, args, err)
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(r)
		},
	}
	cmd.Flags().StringVar(&q.Subtree, "subtree", "", "Root-relative directory to select with surrounding input context")
	cmd.Flags().StringVar(&q.Solution, "solution", "", "Root-relative .sln, .slnx or .slnf file")
	cmd.Flags().StringVar(&q.Base, "base", "", "Git base revision for changed inputs")
	cmd.Flags().StringVar(&q.Head, "head", "", "Git head revision for changed inputs")
	cmd.Flags().StringArrayVar(&namespaces, "namespace", nil, "Match a declared package namespace (repeatable)")
	cmd.Flags().IntVar(&budgetFiles, "budget-files", scanner.DefaultMaxTreeSize, "Inventory entry limit per source, equivalent to --tree-size")
	addMapSettingsFlags(cmd, &flags, opts.displayName)
	cmd.SetUsageFunc(inventoryUsage)
	return cmd
}
