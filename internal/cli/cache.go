package cli

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/war-and-code/dircue/v2/internal/factcache"
)

func newCacheCommand() *cobra.Command {
	var dir string
	var maxBytes int64
	cmd := &cobra.Command{Use: "cache", Short: "Inspect or prune the optional local fact cache", RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() }}
	cmd.PersistentFlags().StringVar(&dir, "cache", "", "Local fact cache directory")
	cmd.AddCommand(&cobra.Command{Use: "stats", Args: cobra.NoArgs, Short: "Report bounded cache storage usage", RunE: func(cmd *cobra.Command, _ []string) error {
		if err := rejectCacheAnalysisFlags(cmd); err != nil {
			return err
		}
		if !cmd.Flags().Changed("cache") {
			dir = os.Getenv("DIRCUE_CACHE_DIR")
		}
		if dir == "" {
			return fmt.Errorf("--cache or DIRCUE_CACHE_DIR is required")
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(factcache.New(dir).Stats())
	}})
	prune := &cobra.Command{Use: "prune", Args: cobra.NoArgs, Short: "Remove oldest cache entries until under the requested size", RunE: func(cmd *cobra.Command, _ []string) error {
		if err := rejectCacheAnalysisFlags(cmd); err != nil {
			return err
		}
		if !cmd.Flags().Changed("cache") {
			dir = os.Getenv("DIRCUE_CACHE_DIR")
		}
		if dir == "" || !cmd.Flags().Changed("max-bytes") || maxBytes < 0 {
			return fmt.Errorf("--cache and nonnegative --max-bytes are required")
		}
		stats, err := factcache.New(dir).Prune(maxBytes)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(stats)
	}}
	prune.Flags().Int64Var(&maxBytes, "max-bytes", 0, "Target maximum cache entry bytes")
	cmd.AddCommand(prune)
	return cmd
}

func rejectCacheAnalysisFlags(cmd *cobra.Command) error {
	var name string
	cmd.InheritedFlags().Visit(func(f *pflag.Flag) {
		if f.Name != "cache" && f.Name != "json" && name == "" {
			name = f.Name
		}
	})
	if name != "" {
		return fmt.Errorf("--%s is not supported by cache", name)
	}
	return nil
}
