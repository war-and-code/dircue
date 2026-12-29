package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/v2/internal/factcache"
)

func newCacheCommand(name string) *cobra.Command {
	var dir string
	var maxBytes int64
	cmd := &cobra.Command{
		Use:     "cache",
		Short:   "Inspect or prune the optional local fact cache",
		Example: "  " + name + " cache stats --cache /local/cache\n  " + name + " cache prune --cache /local/cache --max-bytes 104857600",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := rejectScanControls(cmd, "cache"); err != nil {
				return err
			}
			return cmd.Help()
		},
	}
	cmd.PersistentFlags().StringVar(&dir, "cache", "", "Local fact cache directory (default DIRCUE_CACHE_DIR)")
	open := func(cmd *cobra.Command) (*factcache.Store, error) {
		if err := rejectScanControls(cmd, "cache"); err != nil {
			return nil, err
		}
		if !cmd.Flags().Changed("cache") {
			dir = os.Getenv("DIRCUE_CACHE_DIR")
		}
		if dir == "" {
			return nil, errors.New("--cache or DIRCUE_CACHE_DIR is required")
		}
		return factcache.New(dir), nil
	}
	cmd.AddCommand(&cobra.Command{
		Use:     "stats",
		Args:    cobra.NoArgs,
		Short:   "Report bounded cache storage usage as JSON",
		Example: "  " + name + " cache stats --cache /local/cache",
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, err := open(cmd)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(store.Stats())
		},
	})
	prune := &cobra.Command{
		Use:     "prune",
		Args:    cobra.NoArgs,
		Short:   "Delete oldest cache entries until the requested size is reached",
		Long:    "Delete recognized dircue fact entries in order of modification time, then report remaining usage as JSON. Set --max-bytes 0 to delete all entries. Inspect usage first with cache stats.",
		Example: "  " + name + " cache prune --cache /local/cache --max-bytes 104857600",
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, err := open(cmd)
			if err != nil {
				return err
			}
			if !cmd.Flags().Changed("max-bytes") || maxBytes < 0 {
				return errors.New("a nonnegative --max-bytes is required")
			}
			stats, err := store.Prune(maxBytes)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(stats)
		},
	}
	prune.Flags().Int64Var(&maxBytes, "max-bytes", 0, "Target maximum cache entry bytes")
	cmd.AddCommand(prune)
	return cmd
}

func rejectScanControls(cmd *cobra.Command, name string) error {
	for _, flag := range analysisFlagNames {
		if cmd.Flags().Changed(flag) {
			return fmt.Errorf("--%s is not supported by %s", flag, name)
		}
	}
	return nil
}
