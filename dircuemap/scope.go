package dircuemap

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/internal/profile"
	"github.com/war-and-code/dircue/internal/scanner"
	"github.com/war-and-code/dircue/pkg/mapdoc"
)

// ScopeRequest selects one projection relative to the repository root.
type ScopeRequest struct {
	Subtree  string `json:"subtree,omitempty"`
	Solution string `json:"solution,omitempty"`
	Base     string `json:"base,omitempty"`
	Head     string `json:"head,omitempty"`
}

// ScopedInventory retains whole units including shared sources above the selection.
// InventoryComplete describes discovery. ReasonCodes qualify the projection.
type ScopedInventory struct {
	Source            mapdoc.Source           `json:"source"`
	RuleSet           string                  `json:"rule_set"`
	InventoryComplete bool                    `json:"inventory_complete"`
	ReasonCodes       []string                `json:"reason_codes"`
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

type scopeScan struct {
	changes *scanner.GitChanges
	base    bool
	reasons []string
}

func (s *scopeScan) observeEntries(opts *scanner.Options) {
	if s.changes == nil {
		return
	}
	if s.base {
		opts.GitEntry = s.changes.Base
	} else {
		opts.GitEntry = s.changes.Head
	}
}

func (s *scopeScan) qualify(report *profile.Report) error {
	if report.ResolutionUnits == nil {
		return errors.New("resolution inventory unavailable")
	}
	if s.changes != nil && report.Discovery.Source.Commit == "" {
		return errors.New("Git range requires two bound commits")
	}
	for _, w := range report.Warnings {
		if s.changes != nil && w.Code == "tree_size_limit" {
			return errors.New("Git range requires both committed trees below the inventory entry limit")
		}
		switch w.Code {
		case "tree_size_limit", "file_read_error", "missing_git_object", "walk_error", "permission_denied",
			"git_object_format_unsupported", "git_head_not_found", "git_no_commits_or_corrupt_gitdir":
			if !slices.Contains(s.reasons, w.Code) {
				s.reasons = append(s.reasons, w.Code)
			}
		}
	}
	return nil
}

// Scope inventories resolution evidence before projecting it so enclosing
// settings are retained. It skips language classification and the directory digest.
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
		opts.Source = "git"
	} else if (q.Subtree == "") == (q.Solution == "") {
		return zero, errors.New("choose one subtree, solution, or Git base/head pair")
	}
	for _, p := range []string{q.Subtree, q.Solution} {
		if p != "" && (!fs.ValidPath(p) || strings.ContainsAny(p, "\\:\x00\r\n")) {
			return zero, errors.New("scope requires a clean root-relative path")
		}
	}
	if q.Solution != "" {
		switch strings.ToLower(path.Ext(q.Solution)) {
		case ".sln", ".slnx", ".slnf":
		default:
			return zero, errors.New("expected a solution or solution filter")
		}
	}

	opts.ResolutionUnits = true
	opts.DigestScope = "off"
	opts.CacheDir = ""
	r := ScopeReport{SchemaVersion: "1.0.0", Kind: "map_scope", Scope: q, Status: "complete", ChangedPaths: []string{}}
	var before mapdoc.Document
	var left, right scopeScan
	var err error
	if pair {
		left.base = true
		left.changes = new(scanner.GitChanges)
		right.changes = left.changes
		opts.Revision = q.Base
		before, err = build(ctx, root, opts, &left)
		if err != nil {
			return zero, err
		}
		opts.Revision = q.Head
	}
	after, err := build(ctx, root, opts, &right)
	if err != nil {
		return zero, err
	}
	// Retain both sides even if a changed workspace splits, absorbs a member
	// or selects a different package manager and therefore changes its ID.
	affected := map[string]bool{}
	members := map[string]bool{}
	if pair {
		r.ChangedPaths = right.changes.Paths()
		if len(r.ChangedPaths) > 0 {
			markAssociationChanges(before.ResolutionUnits.Units, after.ResolutionUnits.Units, affected)
		}
		r.Before = left.selectUnits(q, before, r.ChangedPaths, affected, members)
	}
	r.After = *right.selectUnits(q, after, r.ChangedPaths, affected, members)

	project := func(out *ScopedInventory, d mapdoc.Document) {
		partial := false
		for _, u := range d.ResolutionUnits.Units {
			if affected[u.ID] || pair && slices.ContainsFunc(u.Members, func(m string) bool { return members[m] }) {
				out.Units = append(out.Units, u)
				partial = partial || u.Fingerprint.Status != "complete"
			}
		}
		if partial {
			out.ReasonCodes = append(out.ReasonCodes, "unit_incomplete")
		}
		if !pair && len(out.Units) == 0 {
			out.ReasonCodes = append(out.ReasonCodes, "no_matching_units")
		}
		if len(out.ReasonCodes) > 0 {
			r.Status = "partial"
			slices.Sort(out.ReasonCodes)
			out.ReasonCodes = slices.Compact(out.ReasonCodes)
		}
	}
	if pair {
		project(r.Before, before)
	}
	project(&r.After, after)
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	return r, nil
}

// A path outside both input lists can still change a local association.
// For example, a second POM with identical coordinates makes an unchanged
// BOM ambiguous. Merge normalized unit IDs in order without a second index.
func markAssociationChanges(before, after []mapdoc.ResolutionUnit, affected map[string]bool) {
	for len(before) > 0 || len(after) > 0 {
		switch {
		case len(after) == 0 || len(before) > 0 && before[0].ID < after[0].ID:
			affected[before[0].ID] = true
			before = before[1:]
		case len(before) == 0 || after[0].ID < before[0].ID:
			affected[after[0].ID] = true
			after = after[1:]
		default:
			a, b := &before[0], &after[0]
			if a.Fingerprint != b.Fingerprint || a.Coverage != b.Coverage ||
				!slices.Equal(a.ReasonCodes, b.ReasonCodes) || !slices.Equal(a.Members, b.Members) ||
				!slices.Equal(a.Relationships, b.Relationships) || !slices.Equal(a.Conditions, b.Conditions) ||
				!slices.EqualFunc(a.Inputs, b.Inputs, func(x, y mapdoc.ResolutionInput) bool {
					return x.Path == y.Path && x.Status == y.Status && slices.Equal(x.Roles, y.Roles)
				}) {
				affected[a.ID] = true
			}
			before, after = before[1:], after[1:]
		}
	}
}

func (s *scopeScan) selectUnits(q ScopeRequest, d mapdoc.Document, changedPaths []string, affected, members map[string]bool) *ScopedInventory {
	inv := d.ResolutionUnits
	out := &ScopedInventory{
		Source: d.Source, RuleSet: inv.RuleSet, InventoryComplete: inv.InventoryComplete,
		Units: []mapdoc.ResolutionUnit{}, ReasonCodes: append([]string{}, s.reasons...),
	}
	if !inv.InventoryComplete {
		out.ReasonCodes = append(out.ReasonCodes, "inventory_incomplete")
	}
	if len(inv.Unassigned) > 0 {
		out.ReasonCodes = append(out.ReasonCodes, "unassigned_manifests")
	}
	for _, g := range inv.SolutionGroups {
		if g.Path != q.Solution && !(s.changes != nil && (s.changes.Changed(g.Path) || s.changes.Changed(g.Base))) {
			continue
		}
		out.Groups = append(out.Groups, g)
		if g.Status != "complete" {
			out.ReasonCodes = append(out.ReasonCodes, "solution_incomplete")
		}
		for _, m := range g.Members {
			if m.Unit != "" {
				affected[m.Unit] = true
			}
		}
	}
	if q.Solution != "" && len(out.Groups) == 0 {
		out.ReasonCodes = append(out.ReasonCodes, "solution_not_observed")
	}
	prefix := q.Subtree + "/"
	for _, u := range inv.Units {
		if q.Subtree != "" {
			if q.Subtree == "." || u.Root == q.Subtree || strings.HasPrefix(u.Root, prefix) ||
				slices.ContainsFunc(u.Members, func(m string) bool { return strings.HasPrefix(m, prefix) }) {
				affected[u.ID] = true
			}
		}
		if s.changes != nil && (affected[u.ID] || s.touches(u, changedPaths)) {
			affected[u.ID] = true
			for _, m := range u.Members {
				members[m] = true
			}
		}
	}
	return out
}

func (s *scopeScan) touches(u mapdoc.ResolutionUnit, changedPaths []string) bool {
	for _, in := range u.Inputs {
		if s.changes.Changed(in.Path) {
			return true
		}
	}
	// Some inputs, e.g. Maven settings and wrappers, are intentionally
	// recorded as context without hashing their contents into a fingerprint.
	for _, c := range u.Conditions {
		if s.changes.Changed(c.Path) {
			return true
		}
	}
	// Gradle records the presence of buildSrc on the owning script even
	// when only convention code exists and there is no manifest to hash.
	if u.Ecosystem == "gradle" && slices.Contains(u.ReasonCodes, "gradle_buildsrc_uninspected") {
		prefix := path.Join(u.Root, "buildSrc") + "/"
		i, _ := slices.BinarySearch(changedPaths, prefix)
		return i < len(changedPaths) && strings.HasPrefix(changedPaths[i], prefix)
	}
	return false
}
