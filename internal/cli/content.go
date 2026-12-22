package cli

import (
	"fmt"
	"maps"
	"slices"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/v2/internal/scanner"
)

func newContentCommand(o *options) *cobra.Command {
	var opts scanner.ContentOptions
	cmd := &cobra.Command{Use: "content [path]", Short: "Stream regular-file populations and optional bounded content evidence", Long: "Count regular files and logical bytes by filename category and extension, even above --tree-size. The largest top-level directories are ranked by bytes. Optional readers inspect a bounded lexical prefix of the candidate list. Names can contain sensitive text. Use --json for all observations.", Args: pathArgs, RunE: func(cmd *cobra.Command, args []string) error {
		dir := "."
		if len(args) > 0 {
			dir = args[0]
		}
		if o.workers < 0 || o.workers > 1024 || o.maxTreeSize < 1 || opts.Top < 1 {
			return fmt.Errorf("invalid worker count, tree size or prefix count")
		}
		opts.Source = o.source
		opts.Tree = o.tree
		opts.MaxFileBytes = o.maxFileBytes
		opts.TreeSize = o.maxTreeSize
		opts.ErrorPolicy = scanner.ErrorPolicy(o.onError)
		if cmd.Flags().Changed("rev") {
			opts.Revision = o.revision
			if opts.Source == "auto" {
				opts.Source = "git"
			}
		}
		report, err := scanner.Content(cmd.Context(), dir, opts)
		if err != nil {
			return err
		}
		if o.json {
			return writeJSON(cmd.OutOrStdout(), report)
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Content inventory (%s, %s)\n%d files, %d bytes, largest file %d bytes\n", report.Source, report.Status, report.Total.Files, report.Total.Bytes, report.Largest)
		if err != nil {
			return err
		}
		for _, category := range slices.Sorted(maps.Keys(report.Categories)) {
			pop := report.Categories[category]
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s  %d files  %d bytes\n", category, pop.Files, pop.Bytes); err != nil {
				return err
			}
		}
		for _, reason := range slices.Sorted(maps.Keys(report.Omissions)) {
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Omitted or limited %s  %d\n", reason, report.Omissions[reason]); err != nil {
				return err
			}
		}
		for _, p := range report.Prefixes {
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%q  %d files  %d bytes  %s\n", p.Path, p.Files, p.Bytes, p.Category); err != nil {
				return err
			}
		}
		return nil
	}}
	f := cmd.Flags()
	f.IntVar(&opts.Top, "top", 10, "Largest top-level directory prefixes to retain (1–100)")
	f.BoolVar(&opts.Shapes, "shapes", false, "Observe bounded XML and JSON Lines structure without record values")
	f.BoolVar(&opts.SuppressNames, "suppress-names", false, "Suppress field and element names with --shapes")
	f.BoolVar(&opts.Artifacts, "artifacts", false, "Read bounded Go and Java artifact metadata without execution")
	return cmd
}
