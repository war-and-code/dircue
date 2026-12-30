package targets

import (
	"cmp"
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

const maxAssociations = 256
const associationWorkLimit = 1 << 20

func (a Association) validReferences() bool {
	return (a.UnitID != "" || a.ComponentID != "") && len(a.UnitID) <= 2048 && len(a.ComponentID) <= 2048 &&
		(a.MemberID == "" || safePath(a.MemberID)) && (a.Evidence == "." || safePath(a.Evidence))
}

func CompareAssociation(a, b Association) int {
	if n := strings.Compare(a.UnitID, b.UnitID); n != 0 {
		return n
	}
	if n := strings.Compare(a.ComponentID, b.ComponentID); n != 0 {
		return n
	}
	if n := strings.Compare(a.MemberID, b.MemberID); n != 0 {
		return n
	}
	if n := strings.Compare(a.Relation, b.Relation); n != 0 {
		return n
	}
	return strings.Compare(a.Evidence, b.Evidence)
}

// Normalized reports already have canonical order in the common case.
// Avoid copying those slices and never reorder the caller's document.
func inOrder[T any](items []T, compare func(T, T) int) []T {
	if slices.IsSortedFunc(items, compare) {
		return items
	}
	out := slices.Clone(items)
	slices.SortFunc(out, compare)
	return out
}

// Associate joins saved identities without reopening the source. Both indexes
// and expansions have independent admission bounds; output bytes are reserved
// before an association is retained.
func (r *Report) Associate(d *mapdoc.Document) {
	if d == nil {
		return
	}
	delete(r.Omissions, "association_limit")
	byPath := map[string][]Association{}
	byRoot := map[string][]Association{}
	unassigned := map[string]bool{}
	memberUnits := map[string][]string{}
	indexLimit := min(65536, max(256, r.Limits.OutputBytes/128))
	pathOverflow, rootOverflow, memberOverflow := map[string]bool{}, map[string]bool{}, map[string]bool{}
	indexCount, work := 0, 0
	// An overflowing bucket only qualifies targets that use it. Bound
	// bookkeeping for skipped keys independently of the retained rows.
	overflowBudget := indexLimit
	overflowUnknown := false
	mark := func(overflow map[string]bool, key string) {
		if overflow[key] {
			return
		}
		if overflowBudget == 0 {
			overflowUnknown = true
			return
		}
		overflowBudget--
		overflow[key] = true
	}
	reserve := func(overflow map[string]bool, key string, count int) bool {
		if work > associationWorkLimit {
			return false
		}
		if indexCount >= indexLimit || count >= maxAssociations {
			mark(overflow, key)
			return false
		}
		indexCount++
		return true
	}
	add := func(index map[string][]Association, overflow map[string]bool, key string, a Association) {
		work++
		if reserve(overflow, key, len(index[key])) {
			index[key] = append(index[key], a)
		}
	}
	var units []mapdoc.ResolutionUnit
	if d.ResolutionUnits != nil {
		units = inOrder(d.ResolutionUnits.Units, func(a, b mapdoc.ResolutionUnit) int { return strings.Compare(a.ID, b.ID) })
		for _, u := range d.ResolutionUnits.Unassigned {
			unassigned[u.Path] = true
		}
	}
	for _, u := range units {
		u.Members = inOrder(u.Members, strings.Compare)
		u.Inputs = inOrder(u.Inputs, func(a, b mapdoc.ResolutionInput) int { return strings.Compare(a.Path, b.Path) })
		u.Relationships = inOrder(u.Relationships, func(a, b mapdoc.ResolutionRelationship) int {
			return cmp.Or(strings.Compare(a.From, b.From), strings.Compare(a.To, b.To), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Evidence, b.Evidence))
		})
		if work > associationWorkLimit {
			break
		}
		members := map[string]bool{}
		for _, m := range u.Members {
			work++
			if work > associationWorkLimit {
				break
			}
			members[m] = true
			if reserve(memberOverflow, m, len(memberUnits[m])) {
				memberUnits[m] = append(memberUnits[m], u.ID)
			}
		}
		for _, in := range u.Inputs {
			if work > associationWorkLimit {
				break
			}
			a := Association{UnitID: u.ID, Relation: "local_input", Evidence: in.Path}
			if members[in.Path] {
				a.MemberID = in.Path
			}
			add(byPath, pathOverflow, in.Path, a)
		}
		for _, rel := range u.Relationships {
			if work > associationWorkLimit {
				break
			}
			a := Association{UnitID: u.ID, Relation: "declared_local_reference", Evidence: rel.Evidence}
			if members[rel.From] {
				a.MemberID = rel.From
			}
			add(byPath, pathOverflow, rel.To, a)
		}
		add(byRoot, rootOverflow, u.Root, Association{UnitID: u.ID, Relation: "scope_hint", Evidence: u.Root})
	}
	nodes := make([]*mapdoc.Node, 0, len(d.Nodes))
	for i := range d.Nodes {
		if d.Nodes[i].Kind == mapdoc.NodeComponent {
			nodes = append(nodes, &d.Nodes[i])
		}
	}
	slices.SortFunc(nodes, func(a, b *mapdoc.Node) int { return strings.Compare(a.ID, b.ID) })
	for _, node := range nodes {
		if work > associationWorkLimit {
			break
		}
		facts := inOrder(node.Facts, func(a, b mapdoc.Fact) int {
			return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.Value, b.Value), strings.Compare(a.State, b.State))
		})
		for _, fact := range facts {
			work++
			if work > associationWorkLimit {
				break
			}
			if fact.Kind != "artifact_reference" || fact.State != "present" || !safePath(fact.Value) {
				continue
			}
			evidence := inOrder(fact.Evidence, func(a, b mapdoc.Evidence) int {
				return cmp.Or(strings.Compare(string(a.Basis), string(b.Basis)), strings.Compare(a.Path, b.Path))
			})
			for _, ev := range evidence {
				if work > associationWorkLimit {
					break
				}
				if ev.Basis != mapdoc.BasisDeclaredConfig || !safePath(ev.Path) {
					continue
				}
				a := Association{ComponentID: node.ID, Relation: "declared_local_reference", Evidence: ev.Path}
				if memberOverflow[ev.Path] {
					mark(pathOverflow, fact.Value)
				}
				if uids := memberUnits[ev.Path]; len(uids) > 0 {
					a.MemberID = ev.Path
					for _, uid := range uids {
						a.UnitID = uid
						add(byPath, pathOverflow, fact.Value, a)
					}
				} else {
					add(byPath, pathOverflow, fact.Value, a)
				}
			}
		}
	}
	for _, index := range []map[string][]Association{byPath, byRoot} {
		for key, rows := range index {
			slices.SortFunc(rows, CompareAssociation)
			index[key] = slices.Compact(rows)
		}
	}
	// Remove previous derived joins so repeated association is idempotent.
	available := r.Limits.OutputBytes - outputReserve
	for i := range r.Entries {
		e := &r.Entries[i]
		e.Associations = []Association{}
		e.Roles = slices.DeleteFunc(e.Roles, func(s string) bool { return s == "unassigned_manifest" || s == "overlapping_scope" })
		b, _ := json.Marshal(e)
		available -= len(b) + 1
	}
	for i := range r.Entries {
		e := &r.Entries[i]
		if e.ParentArchive != "" {
			continue
		}
		limited := overflowUnknown || pathOverflow[e.Path]
		seen := map[Association]bool{}
		owners := map[string]bool{}
		take := func(rows []Association) {
			for _, a := range rows {
				work++
				if work > associationWorkLimit {
					limited = true
					return
				}
				if !a.validReferences() {
					limited = true
					continue
				}
				if seen[a] {
					continue
				}
				seen[a] = true
				if a.UnitID != "" {
					owners[a.UnitID] = true
				}
				if len(e.Associations) >= maxAssociations {
					limited = true
					return
				}
				encoded, _ := json.Marshal(a)
				cost := len(encoded) + 1
				if cost > available {
					limited = true
					return
				}
				available -= cost
				e.Associations = append(e.Associations, a)
			}
		}
		take(byPath[e.Path])
		for dir := path.Dir(e.Path); ; dir = path.Dir(dir) {
			if work > associationWorkLimit {
				limited = true
				break
			}
			limited = limited || rootOverflow[dir]
			take(byRoot[dir])
			if dir == "." {
				break
			}
		}
		if unassigned[e.Path] {
			e.Roles = append(e.Roles, "unassigned_manifest")
		}
		if len(owners) > 1 {
			e.Roles = append(e.Roles, "overlapping_scope")
		}
		slices.Sort(e.Roles)
		e.Roles = slices.Compact(e.Roles)
		slices.SortFunc(e.Associations, CompareAssociation)
		if limited {
			r.Omissions["association_limit"]++
			r.Status = "partial"
		}
	}
	r.boundOutput()
	r.Finish()
}
