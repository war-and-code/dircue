package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/maphooks"
	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
	git "github.com/war-and-code/dircue/v2/third_party/go-git"
	"github.com/war-and-code/dircue/v2/third_party/go-git/plumbing"
)

type historyRevision struct{ Name, Commit string }

func newHistoryCommand(opts *options) *cobra.Command {
	var tags, revs, cacheDir string
	var first, composition bool
	var every, maxRevisions int
	cmd := &cobra.Command{Use: "history [path]", Short: "Map selected local Git revisions as JSONL", Args: pathArgs, RunE: func(cmd *cobra.Command, args []string) error {
		var unsupported string
		cmd.InheritedFlags().Visit(func(f *pflag.Flag) {
			if f.Name != "json" && unsupported == "" {
				unsupported = f.Name
			}
		})
		if unsupported != "" {
			return fmt.Errorf("--%s is not supported by history", unsupported)
		}
		if !cmd.Flags().Changed("cache") {
			cacheDir = os.Getenv("DIRCUE_CACHE_DIR")
		}
		if maxRevisions < 1 || maxRevisions > 1000 || every < 1 || every > 1000 {
			return fmt.Errorf("history limits must be between 1 and 1000")
		}
		if tags != "" && (revs != "" || first) {
			return fmt.Errorf("--tags cannot be combined with --revs or --first-parent")
		}
		if !first && cmd.Flags().Changed("every") {
			return errors.New("--every requires --first-parent")
		}
		if revs != "" && !first {
			return fmt.Errorf("--revs requires --first-parent")
		}
		if tags == "" && !first {
			return fmt.Errorf("choose --tags or --first-parent")
		}
		root := "."
		if len(args) > 0 {
			root = args[0]
		}
		if cacheDir != "" {
			if _, err := dircuemap.ValidateCacheDir(root, cacheDir); err != nil {
				return err
			}
		}
		if err := validateHistoryGitDir(root); err != nil {
			return err
		}
		repo, err := git.PlainOpen(root)
		if err != nil {
			return fmt.Errorf("open local Git repository: %w", err)
		}
		if closer, ok := repo.Storer.(io.Closer); ok {
			defer closer.Close()
		}
		var selected []historyRevision
		partial := false
		reason := ""
		if tags != "" {
			if _, err := path.Match(tags, ""); err != nil {
				return fmt.Errorf("invalid tag pattern")
			}
			refs, err := repo.Tags()
			if err != nil {
				return err
			}
			var names []string
			seen := 0
			limit := errors.New("tag enumeration limit")
			err = refs.ForEach(func(ref *plumbing.Reference) error {
				if err := cmd.Context().Err(); err != nil {
					return err
				}
				seen++
				if seen > 200000 {
					return limit
				}
				name := ref.Name().Short()
				match, _ := path.Match(tags, name)
				if match {
					i := sort.SearchStrings(names, name)
					if len(names) < maxRevisions {
						names = append(names, "")
						copy(names[i+1:], names[i:])
						names[i] = name
					} else {
						partial = true
						reason = "revision_limit"
						if i < maxRevisions {
							copy(names[i+1:], names[i:maxRevisions-1])
							names[i] = name
						}
					}
				}
				return nil
			})
			refs.Close()
			if errors.Is(err, limit) {
				partial = true
				reason = "history_limit"
			} else if err != nil {
				return err
			}

			for _, name := range names {
				h, err := repo.ResolveRevision(plumbing.Revision("refs/tags/" + name))
				if err != nil {
					partial = true
					reason = "history_unavailable"
					continue
				}
				selected = append(selected, historyRevision{name, h.String()})
			}
		} else {
			start, end := "", "HEAD"
			if revs != "" {
				var ok bool
				start, end, ok = strings.Cut(revs, "..")
				if !ok || start == "" || end == "" || strings.HasPrefix(end, ".") || strings.Contains(end, "..") {
					return fmt.Errorf("--revs requires A..B")
				}
			}
			endHash, err := repo.ResolveRevision(plumbing.Revision(end))
			if err != nil {
				return fmt.Errorf("resolve ending revision: %w", err)
			}
			var startHash string
			if start != "" {
				h, e := repo.ResolveRevision(plumbing.Revision(start))
				if e != nil {
					return fmt.Errorf("resolve starting revision: %w", e)
				}
				startHash = h.String()
			}
			c, err := repo.CommitObject(*endHash)
			if err != nil {
				return err
			}
			steps := 0
			foundStart := start == ""
			for {
				if err := cmd.Context().Err(); err != nil {
					return err
				}
				if steps >= 100000 {
					partial = true
					reason = "history_limit"
					break
				}
				if c.Hash.String() == startHash {
					foundStart = true
					break
				}
				if steps%every == 0 {
					if len(selected) >= maxRevisions {
						partial = true
						reason = "revision_limit"
						break
					}
					selected = append(selected, historyRevision{c.Hash.String(), c.Hash.String()})
				}
				steps++
				if c.NumParents() == 0 {
					if start != "" {
						partial = true
						reason = "history_unavailable"
					}
					break
				}
				c, err = c.Parent(0)
				if err != nil {
					partial = true
					reason = "history_unavailable"
					break
				}
			}
			if !foundStart && !partial {
				partial = true
				reason = "history_unavailable"
			}
			for i, j := 0, len(selected)-1; i < j; i, j = i+1, j-1 {
				selected[i], selected[j] = selected[j], selected[i]
			}
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		emitted := 0
		for _, rev := range selected {
			if err := cmd.Context().Err(); err != nil {
				return err
			}
			ctx := cmd.Context()
			var metrics *profile.MetricsReport
			if composition {
				ctx = maphooks.With(ctx, &maphooks.Hooks{CountLines: true, AfterScan: func(r *profile.Report) error { metrics = r.Metrics; return nil }})
			}
			doc, err := dircuemap.Build(ctx, root, dircuemap.Options{Source: "git", Revision: rev.Commit, CacheDir: cacheDir})
			if err != nil {
				partial = true
				reason = "history_unavailable"
				continue
			}
			emitted++
			if composition {
				if metrics == nil {
					return errors.New("history metrics missing")
				}
				components := map[string]int{}
				for _, n := range doc.Nodes {
					if n.Kind == mapdoc.NodeComponent {
						ecosystem := n.Properties["ecosystem"]
						if ecosystem == "" {
							ecosystem = "unclassified"
						}
						components[ecosystem]++
					}
				}
				if err := enc.Encode(struct {
					Kind          string                    `json:"kind"`
					Revision      string                    `json:"revision"`
					Source        mapdoc.Source             `json:"source"`
					MapStatus     mapdoc.CoverageStatus     `json:"map_status"`
					Components    map[string]int            `json:"components"`
					MetricsStatus string                    `json:"metrics_status"`
					Totals        profile.Counts            `json:"totals"`
					Languages     []profile.LanguageMetrics `json:"languages"`
				}{"history_composition", rev.Name, doc.Source, doc.Status, components, metrics.Status, metrics.Totals, metrics.Languages}); err != nil {
					return err
				}
				continue
			}
			if err := enc.Encode(struct {
				Kind     string          `json:"kind"`
				Revision string          `json:"revision"`
				Map      mapdoc.Document `json:"map"`
			}{"history_revision", rev.Name, doc}); err != nil {
				return err
			}
		}
		status := "complete"
		if partial {
			status = "partial"
		}
		return enc.Encode(struct {
			Kind      string `json:"kind"`
			Status    string `json:"status"`
			Reason    string `json:"reason,omitempty"`
			Revisions int    `json:"revisions"`
		}{"history_coverage", status, reason, emitted})
	}}
	cmd.Flags().BoolVar(&composition, "composition", false, "Emit compact language, line and component time-series rows in place of maps")
	cmd.Flags().StringVar(&tags, "tags", "", "Select local tag names matching a glob")
	cmd.Flags().StringVar(&revs, "revs", "", "Select first-parent revisions in A..B (A excluded)")
	cmd.Flags().BoolVar(&first, "first-parent", false, "Walk first parents from HEAD or the end of --revs")
	cmd.Flags().IntVar(&every, "every", 1, "Retain every Nth first-parent commit")
	cmd.Flags().IntVar(&maxRevisions, "max-revisions", 100, "Maximum emitted revisions (1-1000)")
	cmd.Flags().StringVar(&cacheDir, "cache", "", "Optional local directory for verified language facts")
	return cmd
}

// PlainOpen is used only after a bounded no-symlink audit of a conventional
// self-contained .git directory. Linked worktrees and alternates are refused.
func validateHistoryGitDir(root string) error {
	gitdir := filepath.Join(root, ".git")
	info, err := os.Lstat(gitdir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("history requires a self-contained .git directory")
	}
	if _, err := os.Lstat(filepath.Join(gitdir, "commondir")); !os.IsNotExist(err) {
		return errors.New("history requires local common metadata")
	}
	if _, err := os.Lstat(filepath.Join(gitdir, "objects", "info", "alternates")); err == nil {
		return fmt.Errorf("history does not follow alternate object stores")
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect Git object storage: %w", err)
	}
	count := 0
	err = filepath.WalkDir(gitdir, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		count++
		if count > 200000 {
			return fmt.Errorf("Git metadata inventory exceeds limit")
		}
		if d.Name() == "packed-refs" {
			info, e := d.Info()
			if e != nil {
				return e
			}
			if info.Size() > 16<<20 {
				return fmt.Errorf("packed refs exceeds limit")
			}
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("Git metadata symlinks are unsupported")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("inspect Git metadata: %w", err)
	}
	return nil
}
