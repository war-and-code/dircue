package dircuemap

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/war-and-code/dircue/v2/internal/scanner"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// ScopeRequest selects one projection relative to the repository root.
type ScopeRequest struct {
	Subtree  string `json:"subtree,omitempty"`
	Solution string `json:"solution,omitempty"`
	Base     string `json:"base,omitempty"`
	Head     string `json:"head,omitempty"`
}

// ScopedInventory retains whole units including shared sources above the selection.
type ScopedInventory struct {
	Source            mapdoc.Source           `json:"source"`
	RuleSet           string                  `json:"rule_set"`
	InventoryComplete bool                    `json:"inventory_complete"`
	Units             []mapdoc.ResolutionUnit `json:"units"`
	Groups            []mapdoc.SolutionGroup  `json:"solution_groups,omitempty"`
}

// ScopeReport describes observed input associations only. It is never a map
// suitable for whole-repository absence claims.
type ScopeReport struct {
	SchemaVersion string           `json:"schema_version"`
	Kind          string           `json:"kind"`
	Scope         ScopeRequest     `json:"scope"`
	Status        string           `json:"status"`
	ChangedPaths  []string         `json:"changed_paths"`
	Before        *ScopedInventory `json:"before,omitempty"`
	After         ScopedInventory  `json:"after"`
}

// Scope builds a bounded repository inventory before projecting it so enclosing
// settings are retained. Directory scans skip the whole-tree content digest.
func Scope(ctx context.Context, root string, opts Options, q ScopeRequest) (ScopeReport, error) {
	var zero ScopeReport
	pair := q.Base != "" || q.Head != ""
	if pair {
		if q.Base == "" || q.Head == "" || q.Subtree != "" || q.Solution != "" || opts.Revision != "" || opts.Tree != "" {
			return zero, errors.New("Git range requires both base and head with no other selection")
		}
		if opts.Source != "" && opts.Source != "auto" && opts.Source != "git" {
			return zero, errors.New("Git range requires a Git source")
		}
	} else if (q.Subtree == "") == (q.Solution == "") {
		return zero, errors.New("choose one subtree, solution, or Git base/head pair")
	}
	for _, p := range []string{q.Subtree, q.Solution} {
		if p != "" && (!fs.ValidPath(p) || strings.ContainsAny(p, "\\:\x00\r\n") || !utf8.ValidString(p)) {
			return zero, errors.New("scope requires a clean root-relative path")
		}
	}
	if q.Solution != "" {
		switch strings.ToLower(filepath.Ext(q.Solution)) {
		case ".sln", ".slnx", ".slnf":
		default:
			return zero, errors.New("expected a solution or solution filter")
		}
	}
	if pair {
		opts.Source = "git"
	}
	if opts.Source == "git" || opts.Revision != "" || opts.Tree != "" {
		// Scope requires the actual repository root. Never let implicit parent discovery
		// cross the selected boundary or follow a linked worktree's external gitdir.
		st, err := os.Lstat(filepath.Join(root, ".git"))
		if err != nil || !st.IsDir() {
			return zero, errors.New("Git scope requires a repository root with a local .git directory")
		}
		if _, err := os.Lstat(filepath.Join(root, ".git", "commondir")); !errors.Is(err, fs.ErrNotExist) {
			return zero, errors.New("Git scope requires self-contained metadata")
		}
	}
	opts.ResolutionUnits = true
	opts.DigestScope = "off"
	r := ScopeReport{SchemaVersion: "1.0.0", Kind: "map_scope", Scope: q, Status: "complete", ChangedPaths: []string{}}
	var before mapdoc.Document
	var err error
	if pair {
		opts.Revision = q.Base
		before, err = Build(ctx, root, opts)
		if err != nil {
			return zero, err
		}
		opts.Revision = q.Head
	}
	after, err := Build(ctx, root, opts)
	if err != nil {
		return zero, err
	}
	if after.ResolutionUnits == nil || pair && before.ResolutionUnits == nil {
		return zero, errors.New("resolution inventory unavailable")
	}
	affected := map[string]bool{}
	changed := map[string]bool{}
	if pair {
		limit := opts.MaxFiles
		if limit == 0 {
			limit = DefaultOptions().MaxFiles
		}
		r.ChangedPaths, err = scanner.ChangedGitPaths(ctx, root, before.Source.Commit, after.Source.Commit, limit)
		if err != nil {
			return zero, err
		}
		for _, p := range r.ChangedPaths {
			changed[p] = true
		}
	}
	selectGroups := func(d mapdoc.Document) ScopedInventory {
		inv := d.ResolutionUnits
		out := ScopedInventory{Source: d.Source, RuleSet: inv.RuleSet, InventoryComplete: inv.InventoryComplete, Units: []mapdoc.ResolutionUnit{}}
		if !inv.InventoryComplete || len(inv.Unassigned) > 0 {
			r.Status = "partial"
		}
		for _, g := range inv.SolutionGroups {
			if g.Path != q.Solution && !(pair && (changed[g.Path] || changed[g.Base])) {
				continue
			}
			out.Groups = append(out.Groups, g)
			if g.Status != "complete" {
				r.Status = "partial"
			}
			for _, m := range g.Members {
				if m.Unit != "" {
					affected[m.Unit] = true
				}
			}
		}
		if q.Solution != "" && len(out.Groups) == 0 {
			r.Status = "partial"
		}
		for _, u := range inv.Units {
			if q.Subtree != "" {
				inside := func(p string) bool { return q.Subtree == "." || p == q.Subtree || strings.HasPrefix(p, q.Subtree+"/") }
				if inside(u.Root) {
					affected[u.ID] = true
				}
				for _, m := range u.Members {
					if inside(m) {
						affected[u.ID] = true
					}
				}
			}
			if pair {
				for _, in := range u.Inputs {
					if changed[in.Path] {
						affected[u.ID] = true
						break
					}
				}
			}
		}
		return out
	}
	if pair {
		b := selectGroups(before)
		r.Before = &b
	}
	r.After = selectGroups(after)
	project := func(out *ScopedInventory, d mapdoc.Document) {
		for _, u := range d.ResolutionUnits.Units {
			if !affected[u.ID] {
				continue
			}
			out.Units = append(out.Units, u)
			if u.Fingerprint.Status != "complete" {
				r.Status = "partial"
			}
		}
	}
	if pair {
		project(r.Before, before)
	}
	project(&r.After, after)
	if !pair && len(r.After.Units) == 0 {
		r.Status = "partial"
	}
	return r, nil
}
