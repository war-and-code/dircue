package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/war-and-code/dircue/v2/dircuemap"
	"github.com/war-and-code/dircue/v2/internal/factcache"
	"github.com/war-and-code/dircue/v2/internal/maphooks"
	"github.com/war-and-code/dircue/v2/internal/profile"
	"github.com/war-and-code/dircue/v2/internal/scanner"
	"github.com/war-and-code/dircue/v2/internal/third_party/go-git/plumbing"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

type historyRevision struct{ Name, Commit string }

type historyOptions struct {
	tags, revs, cacheDir string
	first, composition   bool
	every, maxRevisions  int
}

func newHistoryCommand(name string) *cobra.Command {
	var opts historyOptions
	var flags mapSettingsFlags
	cmd := &cobra.Command{
		Use:     "history [path]",
		Short:   "Map selected local Git revisions as JSONL",
		Long:    "Map local tags in lexical order or sample first parents backwards and emit the selected revisions oldest first. Supply a self-contained Git checkout or bare repository. Inspect the final history_coverage row for gaps and limits, and check each revision's own coverage.",
		Example: "  " + name + " history --tags 'v*' --composition /checkout\n  " + name + " history --first-parent --revs v1..HEAD --every 5 --max-revisions 50 /repo.git",
		Args:    pathArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectScanControls(cmd, "history"); err != nil {
				return err
			}
			if !cmd.Flags().Changed("cache") {
				opts.cacheDir = os.Getenv("DIRCUE_CACHE_DIR")
			}
			if opts.maxRevisions < 1 || opts.maxRevisions > 1000 || opts.every < 1 || opts.every > 1000 {
				return errors.New("history limits must be between 1 and 1000")
			}
			if cmd.Flags().Changed("tags") && opts.tags == "" {
				return errors.New("--tags requires a nonempty glob")
			}
			if cmd.Flags().Changed("revs") && opts.revs == "" {
				return errors.New("--revs requires A..B")
			}
			if !opts.first && (cmd.Flags().Changed("every") || cmd.Flags().Changed("revs")) {
				return errors.New("--every and --revs require --first-parent")
			}
			if opts.first == (opts.tags != "") {
				return errors.New("choose exactly one of --tags or --first-parent")
			}
			if _, err := path.Match(opts.tags, ""); err != nil {
				return errors.New("invalid tag pattern")
			}
			root := "."
			if len(args) > 0 {
				root = args[0]
			}
			scan := &options{displayName: name, source: "git", onError: "fail"}
			settings, err := resolveMapSettings(cmd, scan, 0, flags)
			if err != nil {
				return err
			}
			restore := applyMapRuntimeSettings(settings)
			defer restore()
			return opts.run(cmd, root, settings, scan)
		},
	}
	addMapSettingsFlags(cmd, &flags, name)
	cmd.Flags().BoolVar(&opts.composition, "composition", false, "Emit compact language, line and component time-series rows in place of maps")
	cmd.Flags().StringVar(&opts.tags, "tags", "", "Select local tag names matching a glob")
	cmd.Flags().StringVar(&opts.revs, "revs", "", "Select B back to first-parent ancestor A in A..B (A excluded)")
	cmd.Flags().BoolVar(&opts.first, "first-parent", false, "Walk first parents from HEAD or the end of --revs")
	cmd.Flags().IntVar(&opts.every, "every", 1, "Retain every Nth first-parent commit")
	cmd.Flags().IntVar(&opts.maxRevisions, "max-revisions", 100, "Maximum emitted revisions (1-1000)")
	cmd.Flags().StringVar(&opts.cacheDir, "cache", "", "Optional local directory for verified language facts (default DIRCUE_CACHE_DIR)")
	return cmd
}

func (o historyOptions) selectTags(ctx context.Context, repo *scanner.LocalHistory) ([]historyRevision, string, error) {
	refs, err := repo.References()
	if err != nil {
		return nil, "", err
	}
	reason := ""
	seen := 0
	var tags []*plumbing.Reference
	limit := errors.New("tag enumeration limit")
	err = refs.ForEach(func(ref *plumbing.Reference) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		seen++
		if seen > 200_000 {
			return limit
		}
		if !ref.Name().IsTag() {
			return nil
		}
		name := strings.TrimPrefix(ref.Name().String(), "refs/tags/")
		if match, _ := path.Match(o.tags, name); !match {
			return nil
		}
		// Keep the first N tag names regardless of loose or packed ref order.
		i, _ := slices.BinarySearchFunc(tags, ref.Name(), func(t *plumbing.Reference, n plumbing.ReferenceName) int {
			return strings.Compare(t.Name().String(), n.String())
		})
		if len(tags) == o.maxRevisions {
			reason = "revision_limit"
			if i == len(tags) {
				return nil
			}
			tags = tags[:len(tags)-1]
		}
		tags = slices.Insert(tags, i, ref)
		return nil
	})
	if errors.Is(err, limit) {
		reason = "history_limit"
	} else if err != nil {
		return nil, "", err
	}
	selected := make([]historyRevision, 0, len(tags))
	for _, ref := range tags {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if !utf8.ValidString(ref.Name().String()) || ref.Name().Validate() != nil {
			reason = "history_unavailable"
			continue
		}
		// A packed tag lookup by name would scan packed-refs again per tag.
		rev := ref.Hash().String()
		if ref.Type() == plumbing.SymbolicReference {
			rev = ref.Name().String()
		}
		h, err := repo.Resolve(rev)
		if err != nil {
			reason = "history_unavailable"
			continue
		}
		selected = append(selected, historyRevision{strings.TrimPrefix(ref.Name().String(), "refs/tags/"), h.String()})
	}
	return selected, reason, nil
}

func (o historyOptions) selectParents(ctx context.Context, repo *scanner.LocalHistory) ([]historyRevision, string, error) {
	start, end := "", "HEAD"
	if o.revs != "" {
		var ok bool
		start, end, ok = strings.Cut(o.revs, "..")
		if !ok || start == "" || end == "" || strings.HasPrefix(end, ".") || strings.Contains(end, "..") {
			return nil, "", errors.New("--revs requires A..B")
		}
	}
	endHash, err := repo.Resolve(end)
	if err != nil {
		if repo.IsShallow() && (errors.Is(err, plumbing.ErrReferenceNotFound) || errors.Is(err, plumbing.ErrObjectNotFound)) {
			return nil, "history_unavailable", nil
		}
		return nil, "", fmt.Errorf("resolve ending revision: %w", err)
	}
	var startHash plumbing.Hash
	if start != "" {
		startHash, err = repo.Resolve(start)
		if err != nil {
			if repo.IsShallow() && (errors.Is(err, plumbing.ErrReferenceNotFound) || errors.Is(err, plumbing.ErrObjectNotFound)) {
				return nil, "history_unavailable", nil
			}
			return nil, "", fmt.Errorf("resolve starting revision: %w", err)
		}
	}
	c, err := repo.Commit(endHash)
	if err != nil {
		return nil, "", err
	}
	var selected []historyRevision
	reason := ""
	for steps := 0; c.Hash != startHash; steps++ {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if steps >= 100_000 {
			reason = "history_limit"
			break
		}
		if steps%o.every == 0 {
			if len(selected) < o.maxRevisions {
				id := c.Hash.String()
				selected = append(selected, historyRevision{id, id})
			} else {
				reason = "revision_limit"
				// An explicit range still needs its lower bound verified.
				if start == "" {
					break
				}
			}
		}
		if c.NumParents() == 0 {
			if start != "" {
				return nil, "", errors.New("--revs requires A to be a first-parent ancestor of B")
			}
			break
		}
		if repo.ShallowBoundary(c.Hash) {
			reason = "history_unavailable"
			break
		}
		c, err = c.Parent(0)
		if err != nil {
			reason = "history_unavailable"
			break
		}
	}
	// Without the requested boundary we cannot know which rows belong
	// exclusively to B. In particular A may be on another branch.
	if start != "" && (c == nil || c.Hash != startHash) {
		return nil, reason, nil
	}
	slices.Reverse(selected)
	return selected, reason, nil
}

func (o historyOptions) run(cmd *cobra.Command, root string, settings resolvedMapSettings, scan *options) error {
	ctx := cmd.Context()
	cacheDir, err := dircuemap.ValidateCacheDir(root, o.cacheDir)
	if err != nil {
		return err
	}
	repo, err := scanner.OpenLocalHistory(ctx, root)
	if err != nil {
		return fmt.Errorf("open local Git repository: %w", err)
	}
	selectRevisions := o.selectTags
	if o.first {
		selectRevisions = o.selectParents
	}
	selected, reason, err := selectRevisions(ctx, repo)
	closeErr := repo.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}

	enc := json.NewEncoder(cmd.OutOrStdout())
	emitted := 0
	cache := factcache.NewHistory(cacheDir)
	build := settings.buildOptions(scan, "")
	build.CacheDir = cacheDir
	for _, rev := range selected {
		if err := ctx.Err(); err != nil {
			return err
		}
		var metrics *profile.MetricsReport
		hooks := &maphooks.Hooks{FactCache: cache, CountLines: o.composition}
		if o.composition {
			hooks.AfterScan = func(r *profile.Report) error { metrics = r.Metrics; return nil }
		}
		build.Revision = rev.Commit
		doc, err := dircuemap.Build(maphooks.With(ctx, hooks), root, build)
		if err != nil {
			reason = "history_unavailable"
			continue
		}
		emitted++
		if o.composition {
			if err := writeHistoryComposition(enc, rev.Name, doc, metrics); err != nil {
				return err
			}
			continue
		}
		applyMapSettings(&doc, settings)
		if err := enc.Encode(struct {
			Kind     string          `json:"kind"`
			Revision string          `json:"revision"`
			Map      mapdoc.Document `json:"map"`
		}{"history_revision", rev.Name, doc}); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	status := "complete"
	if reason != "" {
		status = "partial"
	}
	return enc.Encode(struct {
		Kind      string `json:"kind"`
		Status    string `json:"status"`
		Reason    string `json:"reason,omitempty"`
		Revisions int    `json:"revisions"`
	}{"history_coverage", status, reason, emitted})
}

func writeHistoryComposition(enc *json.Encoder, rev string, doc mapdoc.Document, metrics *profile.MetricsReport) error {
	if metrics == nil {
		return errors.New("history metrics missing")
	}
	components := map[string]int{}
	for _, node := range doc.Nodes {
		if node.Kind == mapdoc.NodeComponent {
			ecosystem := node.Properties["ecosystem"]
			if ecosystem == "" {
				ecosystem = "unclassified"
			}
			components[ecosystem]++
		}
	}
	return enc.Encode(struct {
		Kind          string                    `json:"kind"`
		Revision      string                    `json:"revision"`
		Source        mapdoc.Source             `json:"source"`
		MapStatus     mapdoc.CoverageStatus     `json:"map_status"`
		Components    map[string]int            `json:"components"`
		MetricsStatus string                    `json:"metrics_status"`
		Totals        profile.Counts            `json:"totals"`
		Languages     []profile.LanguageMetrics `json:"languages"`
	}{"history_composition", rev, doc.Source, doc.Status, components, metrics.Status, metrics.Totals, metrics.Languages})
}
