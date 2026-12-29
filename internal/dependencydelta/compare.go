package dependencydelta

import (
	"cmp"
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/war-and-code/dircue/v2/internal/manifestfacts"
	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

// Compare compares paired units. A nil unit is permitted only when its absence
// has independently been established in a compatible, complete saved scope.
func Compare(base, head *mapdoc.ResolutionUnit, left, right *Index, limits Limits) Delta {
	if base == nil && head == nil {
		return Unavailable("missing_unit_observation")
	}
	if limits.Rows <= 0 {
		limits.Rows = 2048
	}
	limits.Rows = min(limits.Rows, 2048)
	if limits.OutputBytes <= 0 {
		limits.OutputBytes = 1 << 20
	}
	if limits.ValueBytes <= 0 {
		limits.ValueBytes = 4096
	}
	limits.ValueBytes = min(limits.ValueBytes, 4096)
	d := empty()
	if base != nil && (left == nil || !left.available) || head != nil && (right == nil || !right.available) {
		return Unavailable("missing_declaration_observation")
	}
	a, baseCoverage := collect(base, left, &d)
	b, headCoverage := collect(head, right, &d)
	if identicalCompleteInputs(base, head) && !slices.EqualFunc(a, b, func(a, b Declaration) bool { return recordIdentityCompare(a, b) == 0 }) {
		d.qualify("conflicting_declaration_evidence", "", "conflicting_declaration_evidence")
	}
	variantCoverage := variantCoverage(base, head, left, right)
	// Match exact values first, then pair a changed variant only when exactly one
	// old and one new declaration remain for the same manifest and coordinate.
	old, newer := map[string][]Declaration{}, map[string][]Declaration{}
	for _, v := range a {
		old[group(v)] = append(old[group(v)], v)
	}
	for _, v := range b {
		newer[group(v)] = append(newer[group(v)], v)
	}
	keys := map[string]bool{}
	for k := range old {
		keys[k] = true
	}
	for k := range newer {
		keys[k] = true
	}
	ordered := make([]string, 0, len(keys))
	for k := range keys {
		ordered = append(ordered, k)
	}
	slices.Sort(ordered)
	for _, k := range ordered {
		x, y := old[k], newer[k]
		slices.SortFunc(x, recordCompare)
		slices.SortFunc(y, recordCompare)
		var missing, added []Declaration
		i, j := 0, 0
		for i < len(x) || j < len(y) {
			switch {
			case j == len(y) || i < len(x) && recordIdentityCompare(x[i], y[j]) < 0:
				missing = append(missing, x[i])
				i++
			case i == len(x) || recordIdentityCompare(x[i], y[j]) > 0:
				added = append(added, y[j])
				j++
			default:
				i++
				j++
			}
		}
		pair := len(missing) == 1 && len(added) == 1
		if pair && missing[0].Key != added[0].Key && (d.Coverage != "complete" || len(x) != 1 || len(y) != 1 || !variantCoverage[missing[0].Manifest]) {
			pair = false
		}
		if pair {
			d.Changed = append(d.Changed, Change{BaseValue: missing[0], HeadValue: added[0]})
		} else {
			for _, v := range missing {
				if headCoverage.absenceKnown(v.Manifest) {
					d.Removed = append(d.Removed, v)
				} else {
					d.qualify("missing_or_truncated_input", v.Manifest, "declaration_absence_unverified")
				}
			}
			for _, v := range added {
				if baseCoverage.absenceKnown(v.Manifest) {
					d.Added = append(d.Added, v)
				} else {
					d.qualify("missing_or_truncated_input", v.Manifest, "declaration_absence_unverified")
				}
			}
			if len(missing) > 0 && len(added) > 0 {
				d.qualify("ambiguous_declaration_match", "", "ambiguous_declaration_match")
			}
		}
	}
	structure(base, head, left, right, &d)
	slices.SortFunc(d.Added, recordCompare)
	slices.SortFunc(d.Removed, recordCompare)
	slices.SortFunc(d.StructuralChanges, func(a, b Signal) int { return strings.Compare(a.Path+"\x00"+a.Code, b.Path+"\x00"+b.Code) })
	d.StructuralChanges = slices.Compact(d.StructuralChanges)
	slices.Sort(d.Reasons)
	d.Reasons = slices.Compact(d.Reasons)
	// Discard whole observations instead of truncating coordinates into false identities.
	valid := func(v Declaration) bool {
		for _, s := range []string{v.Manifest, v.Ecosystem, v.Key, v.Coordinate, v.Version, v.Scope, v.Optional, v.Type, v.Classifier} {
			if len(s) > limits.ValueBytes {
				return false
			}
		}
		return true
	}
	omitted := false
	d.Added = slices.DeleteFunc(d.Added, func(v Declaration) bool {
		if !valid(v) {
			omitted = true
			return true
		}
		return false
	})
	d.Removed = slices.DeleteFunc(d.Removed, func(v Declaration) bool {
		if !valid(v) {
			omitted = true
			return true
		}
		return false
	})
	d.Changed = slices.DeleteFunc(d.Changed, func(v Change) bool {
		if !valid(v.BaseValue) || !valid(v.HeadValue) {
			omitted = true
			return true
		}
		return false
	})
	for i := range d.StructuralChanges {
		if len(d.StructuralChanges[i].Path) > limits.ValueBytes {
			d.StructuralChanges[i].Path = ""
			omitted = true
		}
	}
	for len(d.Added)+len(d.Removed)+len(d.Changed)+len(d.StructuralChanges) > limits.Rows {
		drop(&d)
		omitted = true
	}
	if omitted {
		d.limit()
		for len(d.Added)+len(d.Removed)+len(d.Changed)+len(d.StructuralChanges) > limits.Rows {
			if !drop(&d) {
				break
			}
		}
	}
	data, _ := json.Marshal(d)
	if len(data) > limits.OutputBytes {
		d.limit()
		data, _ = json.Marshal(d)
		size := len(data)
		for size > limits.OutputBytes {
			removed, ok := dropSized(&d)
			if !ok {
				break
			}
			size -= removed
		}
	}
	return d
}

// A changed supporting input (including a catalog or inherited configuration)
// may explain changed declarations. Only identical complete unit input sets
// can establish this contradiction without evaluating those inputs.
func identicalCompleteInputs(a, b *mapdoc.ResolutionUnit) bool {
	if a == nil || b == nil || len(a.Inputs) == 0 || len(a.Inputs) != len(b.Inputs) {
		return false
	}
	left := make(map[string]mapdoc.ResolutionInput, len(a.Inputs))
	for _, in := range a.Inputs {
		if in.Status != "complete" || in.SHA256 == "" {
			return false
		}
		left[in.Path] = in
	}
	if len(left) != len(a.Inputs) {
		return false
	}
	for _, in := range b.Inputs {
		old, ok := left[in.Path]
		if !ok || in.Status != "complete" || in.SHA256 == "" || old.SHA256 != in.SHA256 || !slices.Equal(sorted(old.Roles), sorted(in.Roles)) {
			return false
		}
		delete(left, in.Path)
	}
	return len(left) == 0
}
func variantCoverage(a, b *mapdoc.ResolutionUnit, left, right *Index) map[string]bool {
	valid := func(u *mapdoc.ResolutionUnit, x *Index) map[string]bool {
		out := map[string]bool{}
		if u != nil && x != nil {
			for _, in := range u.Inputs {
				f, ok := boundFact(x, in)
				out[in.Path] = ok && f.RemainderSHA256 != "" && !f.Unmodeled
			}
		}
		return out
	}
	x, y := valid(a, left), valid(b, right)
	for p, ok := range x {
		x[p] = ok && y[p]
	}
	return x
}
func group(v Declaration) string {
	return v.Manifest + "\x00" + v.Ecosystem + "\x00" + v.CoordinateKey()
}
func (v Declaration) CoordinateKey() string {
	if v.Ecosystem == "maven" {
		return v.Coordinate
	}
	return v.Key
}
func recordCompare(a, b Declaration) int {
	return cmp.Or(recordIdentityCompare(a, b), strings.Compare(a.Coordinate, b.Coordinate))
}
func recordIdentityCompare(a, b Declaration) int {
	return cmp.Or(strings.Compare(a.Manifest, b.Manifest), strings.Compare(a.Ecosystem, b.Ecosystem), strings.Compare(a.Key, b.Key), strings.Compare(a.Version, b.Version), strings.Compare(a.Scope, b.Scope), strings.Compare(a.Optional, b.Optional), strings.Compare(a.Type, b.Type), strings.Compare(a.Classifier, b.Classifier))
}
func (d *Delta) qualify(code, p, reason string) {
	d.Coverage = "partial"
	if code != "" {
		d.StructuralChanges = append(d.StructuralChanges, Signal{Code: code, Path: p})
	}
	if reason != "" {
		d.Reasons = append(d.Reasons, reason)
	}
}
func (d *Delta) limit() {
	d.Coverage = "partial"
	s := Signal{Code: "delta_limit_reached"}
	if !slices.Contains(d.StructuralChanges, s) {
		d.StructuralChanges = append(d.StructuralChanges, s)
	}
	if !slices.Contains(d.Reasons, "delta_limit_reached") {
		d.Reasons = append(d.Reasons, "delta_limit_reached")
		slices.Sort(d.Reasons)
	}
}
func drop(d *Delta) bool {
	_, ok := dropSized(d)
	return ok
}
func dropSized(d *Delta) (int, bool) {
	var value any
	if len(d.Changed) > 0 {
		value = d.Changed[len(d.Changed)-1]
		d.Changed = d.Changed[:len(d.Changed)-1]
	} else if len(d.Removed) > 0 {
		value = d.Removed[len(d.Removed)-1]
		d.Removed = d.Removed[:len(d.Removed)-1]
	} else if len(d.Added) > 0 {
		value = d.Added[len(d.Added)-1]
		d.Added = d.Added[:len(d.Added)-1]
	} else {
		for i := len(d.StructuralChanges) - 1; i >= 0; i-- {
			if d.StructuralChanges[i].Code != "delta_limit_reached" {
				value = d.StructuralChanges[i]
				d.StructuralChanges = append(d.StructuralChanges[:i], d.StructuralChanges[i+1:]...)
				b, _ := json.Marshal(value)
				return len(b), true
			}
		}
		for i := len(d.Reasons) - 1; i >= 0; i-- {
			if d.Reasons[i] != "delta_limit_reached" {
				value = d.Reasons[i]
				d.Reasons = append(d.Reasons[:i], d.Reasons[i+1:]...)
				b, _ := json.Marshal(value)
				return len(b), true
			}
		}
		return 0, false
	}
	b, _ := json.Marshal(value)
	return len(b), true
}

// A declaration proves its own presence. Absence requires complete direct
// observations for its manifest or proof that the manifest is outside the unit.
type declarationPopulation struct {
	members            map[string]bool
	membershipComplete bool
}

func (p declarationPopulation) absenceKnown(manifest string) bool {
	complete, member := p.members[manifest]
	if member {
		return complete
	}
	return p.membershipComplete
}

func collect(u *mapdoc.ResolutionUnit, x *Index, d *Delta) ([]Declaration, declarationPopulation) {
	var out []Declaration
	if u == nil {
		return out, declarationPopulation{membershipComplete: true}
	}
	population := declarationPopulation{members: make(map[string]bool, len(u.Members)), membershipComplete: u.Coverage.LocalMembership == "complete" && !x.absenceGaps}
	for _, p := range u.Members {
		population.members[p] = false
	}
	for _, in := range u.Inputs {
		if _, member := population.members[in.Path]; member && !x.absenceGaps {
			population.members[in.Path] = in.Status == "complete"
		}
	}
	if !slices.Contains([]string{"maven", "nuget", "npm", "pnpm", "yarn", "bun", "go", "python", "cargo", "gradle"}, u.Ecosystem) {
		d.qualify("unmodeled_or_conditional_declaration", "", "unsupported_ecosystem")
	}
	if x.partial {
		d.qualify("missing_or_truncated_input", "", "declaration_retention_incomplete")
	}
	if u.Coverage.LocalMembership != "complete" || u.Coverage.LocalInputs != "complete" {
		d.qualify("missing_or_truncated_input", "", "incomplete_unit_inputs")
	}
	if len(u.Conditions) > 0 {
		d.qualify("unmodeled_or_conditional_declaration", "", "unevaluated_resolution_conditions")
	}
	for _, p := range u.Members {
		q, ok := x.projects[p]
		if u.Ecosystem != "gradle" && (!ok || q.absencePartial) {
			population.members[p] = false
		}
		if !ok && u.Ecosystem != "gradle" {
			d.qualify("missing_or_truncated_input", p, "missing_manifest_declarations")
			continue
		}
		if q.partial {
			d.qualify("unmodeled_or_conditional_declaration", p, "incomplete_static_declarations")
		}
		out = append(out, q.records...)
	}
	if u.Ecosystem == "gradle" {
		for _, c := range u.Conditions {
			if c.Path == u.Root || c.Path == "." {
				for p := range population.members {
					population.members[p] = false
				}
				break
			}
			if _, member := population.members[c.Path]; member {
				population.members[c.Path] = false
			}
		}
		catalogPath := path.Join(u.Root, "gradle/libs.versions.toml")
		var catalogInput mapdoc.ResolutionInput
		for _, in := range u.Inputs {
			if in.Path == catalogPath {
				catalogInput = in
				break
			}
		}
		catalogFact, catalogBound := boundFact(x, catalogInput)
		for _, g := range u.GradleDependencies {
			if g.Kind != "dependency" {
				continue
			}
			value := g.Value
			if strings.HasPrefix(value, "libs.") {
				entry, ok := x.catalogs[catalogPath][strings.TrimPrefix(value, "libs.")]
				if !catalogBound || !ok || catalogFact.CatalogStatus == "" {
					population.members[g.Evidence] = false
					d.qualify("unmodeled_or_conditional_declaration", g.Evidence, "missing_default_catalog_evidence")
					continue
				}
				if catalogFact.CatalogStatus != "complete" {
					population.members[g.Evidence] = false
					d.qualify("unmodeled_or_conditional_declaration", catalogPath, "partial_default_catalog_evidence")
				}
				value = entry.Module
				if entry.Version != "" {
					value += ":" + entry.Version
				}
			}
			v := strings.Split(value, ":")
			if g.State != "declared" || len(v) < 2 || len(v) > 3 || !atom(v[0]) || !atom(v[1]) || len(v) == 3 && !literalVersion(v[2]) || !atom(g.Configuration) {
				population.members[g.Evidence] = false
				d.qualify("unmodeled_or_conditional_declaration", g.Evidence, "incomplete_static_declarations")
				continue
			}
			version := ""
			if len(v) == 3 {
				version = v[2]
			}
			out = append(out, Declaration{Manifest: g.Evidence, Ecosystem: "gradle", Key: v[0] + ":" + v[1], Coordinate: v[0] + ":" + v[1], Version: version, Scope: g.Configuration})
		}
		d.qualify("unmodeled_or_conditional_declaration", "", "gradle_static_subset")
	}
	slices.SortFunc(out, recordCompare)
	return slices.CompactFunc(out, func(a, b Declaration) bool { return recordIdentityCompare(a, b) == 0 }), population
}

func structure(a, b *mapdoc.ResolutionUnit, left, right *Index, d *Delta) {
	identityChanged := identityPopulationChanges(*d)
	directEdits := make(map[string]bool)
	for _, change := range d.Changed {
		directEdits[change.BaseValue.Manifest] = true
	}
	members := map[string]bool{}
	if a != nil {
		for _, p := range a.Members {
			members[p] = true
		}
	}
	if b != nil {
		for _, p := range b.Members {
			members[p] = true
		}
	}
	old, next := map[string]mapdoc.ResolutionInput{}, map[string]mapdoc.ResolutionInput{}
	if a != nil {
		for _, in := range a.Inputs {
			old[in.Path] = in
		}
	}
	if b != nil {
		for _, in := range b.Inputs {
			next[in.Path] = in
		}
	}
	if a != nil && b != nil {
		x, y := slices.Clone(a.Members), slices.Clone(b.Members)
		slices.Sort(x)
		slices.Sort(y)
		if !slices.Equal(x, y) {
			d.StructuralChanges = append(d.StructuralChanges, Signal{Code: "workspace_membership_changed"})
		}
		if !slices.Equal(encodedSet(a.Relationships), encodedSet(b.Relationships)) {
			for _, r := range append(slices.Clone(a.Relationships), b.Relationships...) {
				code := "workspace_membership_changed"
				if r.Kind == "parent" || r.Kind == "bom-import" {
					code = "parent_or_bom_changed"
				}
				d.StructuralChanges = append(d.StructuralChanges, Signal{Code: code, Path: r.Evidence})
			}
		}
		if !slices.Equal(encodedSet(unexplainedReferences(a)), encodedSet(unexplainedReferences(b))) {
			d.qualify("unexplained_input_change", "", "external_reference_evidence_changed")
		}
	}
	paths := map[string]bool{}
	for p := range old {
		paths[p] = true
	}
	for p := range next {
		paths[p] = true
	}
	ordered := make([]string, 0, len(paths))
	for p := range paths {
		ordered = append(ordered, p)
	}
	slices.Sort(ordered)
	for _, p := range ordered {
		x, had := old[p]
		y, has := next[p]
		if had && x.Status != "complete" || has && y.Status != "complete" {
			d.qualify("missing_or_truncated_input", p, "incomplete_input_bytes")
			continue
		}
		xf, xok := boundFact(left, x)
		yf, yok := boundFact(right, y)
		if members[p] {
			if had && !xok || has && !yok {
				d.qualify("missing_or_truncated_input", p, "missing_manifest_facts")
			}
			if had && xok && xf.RemainderSHA256 == "" || has && yok && yf.RemainderSHA256 == "" {
				d.qualify("unmodeled_or_conditional_declaration", p, "missing_structural_evidence")
			}
		}
		if xok && xf.Unmodeled || yok && yf.Unmodeled {
			d.qualify("unmodeled_or_conditional_declaration", p, "unmodeled_static_input")
		}
		if had && has && x.SHA256 != "" && x.SHA256 == y.SHA256 && slices.Equal(sorted(x.Roles), sorted(y.Roles)) {
			continue
		}
		if had && has && !slices.Equal(sorted(x.Roles), sorted(y.Roles)) {
			d.qualify("unexplained_input_change", p, "input_roles_changed")
		}
		before := len(d.StructuralChanges)
		role := structuralRole(p, append(slices.Clone(x.Roles), y.Roles...))
		if role != "" {
			d.StructuralChanges = append(d.StructuralChanges, Signal{Code: role, Path: p})
		}
		if !had || !has {
			if role == "" {
				d.qualify("unexplained_input_change", p, "missing_structural_evidence")
			}
			continue
		}
		if xok && yok {
			compareDetails(xf, yf, p, d)
		}
		if left != nil && right != nil {
			lp, rp := left.projects[p], right.projects[p]
			codes := map[string]bool{}
			for c := range lp.structural {
				codes[c] = true
			}
			for c := range rp.structural {
				codes[c] = true
			}
			for c := range codes {
				if lp.structural[c] != rp.structural[c] {
					d.StructuralChanges = append(d.StructuralChanges, Signal{Code: c, Path: p})
				}
			}
		}
		if xok && yok && path.Base(p) == "pom.xml" {
			orderAvailable := func(f manifestfacts.File, index *Index) bool {
				q, ok := index.projects[p]
				return len(f.Order) > 0 || ok && !q.partial && len(q.records) == 0
			}
			if orderAvailable(xf, left) && orderAvailable(yf, right) {
				changed, ambiguous := commonOrderChanged(xf.Order, yf.Order)
				if changed && !ambiguous {
					d.StructuralChanges = append(d.StructuralChanges, Signal{Code: "declaration_order_changed", Path: p})
				}
				if ambiguous {
					d.qualify("declaration_order_unknown", p, "ambiguous_declaration_order")
				}
			} else if identityChanged[p] || xf.OrderSHA256 != yf.OrderSHA256 {
				// Whole-order digests cannot distinguish reordering from a
				// changed occurrence count when common tokens were capped.
				d.qualify("declaration_order_unknown", p, "missing_declaration_order_evidence")
			}
		}
		if !xok || !yok || xf.RemainderSHA256 == "" || yf.RemainderSHA256 == "" {
			d.qualify("unmodeled_or_conditional_declaration", p, "missing_structural_evidence")
			continue
		}
		if xf.RemainderSHA256 != yf.RemainderSHA256 {
			d.qualify("unexplained_input_change", p, "unmodeled_input_remainder_changed")
		}
		if xf.OrderSHA256 == "" || yf.OrderSHA256 == "" {
			d.qualify("declaration_order_unknown", p, "missing_declaration_order_evidence")
		} else if path.Base(p) != "pom.xml" && xf.OrderSHA256 != yf.OrderSHA256 && !identityChanged[p] {
			d.StructuralChanges = append(d.StructuralChanges, Signal{Code: "declaration_order_changed", Path: p})
		}
		if len(d.StructuralChanges) == before && !identityChanged[p] && !directEdits[p] {
			// A semantic normalizer can erase comments, layout or equivalent
			// spellings. Surface the unexplained byte change to the caller.
			d.qualify("unexplained_input_change", p, "unexplained_input_bytes")
		}
	}
}
func compareDetails(a, b manifestfacts.File, p string, d *Delta) {
	type detail struct{ a, b, code string }
	var fields []detail
	base := strings.ToLower(path.Base(p))
	if base == "pom.xml" {
		fields = []detail{{a.ExclusionsSHA256, b.ExclusionsSHA256, "exclusions_changed"}, {a.IndirectionSHA256, b.IndirectionSHA256, "property_or_version_indirection_changed"}, {a.ProfilesSHA256, b.ProfilesSHA256, "profiles_changed"}, {a.ImportsSHA256, b.ImportsSHA256, "parent_or_bom_changed"}}
	} else if strings.HasSuffix(base, "proj") || strings.HasSuffix(base, ".props") || strings.HasSuffix(base, ".targets") {
		fields = []detail{{a.ImportsSHA256, b.ImportsSHA256, "conditional_imports_changed"}}
	}
	for _, f := range fields {
		if f.a == "" || f.b == "" {
			d.qualify("unmodeled_or_conditional_declaration", p, "missing_structural_evidence")
		} else if f.a != f.b {
			d.qualify(f.code, p, "resolution_sensitive_declaration_change")
		}
	}
}

// Common source order is independent of additions/removals. Duplicate identity
// tokens cannot uniquely bind occurrences and keep an explicit qualification.
func commonOrderChanged(a, b []string) (bool, bool) {
	ac, bc := map[string]int{}, map[string]int{}
	for _, v := range a {
		ac[v]++
	}
	for _, v := range b {
		bc[v]++
	}
	ambiguous := false
	common := map[string]int{}
	for v, n := range ac {
		if bc[v] > 0 {
			common[v] = min(n, bc[v])
			if n > 1 || bc[v] > 1 {
				ambiguous = true
			}
		}
	}
	filter := func(values []string) []string {
		seen := map[string]int{}
		out := make([]string, 0, len(values))
		for _, v := range values {
			if seen[v] < common[v] {
				out = append(out, v)
				seen[v]++
			}
		}
		return out
	}
	return !slices.Equal(filter(a), filter(b)), ambiguous
}
func sorted(v []string) []string { v = slices.Clone(v); slices.Sort(v); return v }
func encodedSet[T any](values []T) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		b, _ := json.Marshal(v)
		out = append(out, string(b))
	}
	slices.Sort(out)
	return slices.Compact(out)
}
func boundFact(x *Index, in mapdoc.ResolutionInput) (manifestfacts.File, bool) {
	if x == nil {
		return manifestfacts.File{}, false
	}
	f, ok := x.files[in.Path]
	return f, ok && in.Status == "complete" && f.Status == "complete" && in.SHA256 != "" && f.SHA256 == in.SHA256
}
func identityPopulationChanges(d Delta) map[string]bool {
	changed := map[string]bool{}
	for _, v := range d.Added {
		changed[v.Manifest] = true
	}
	for _, v := range d.Removed {
		changed[v.Manifest] = true
	}
	for _, v := range d.Changed {
		if v.BaseValue.Key != v.HeadValue.Key {
			changed[v.BaseValue.Manifest] = true
		}
	}
	return changed
}
func unexplainedReferences(u *mapdoc.ResolutionUnit) []mapdoc.ResolutionExternalReference {
	var out []mapdoc.ResolutionExternalReference
	for _, r := range u.ExternalReferences {
		if r.Kind == "maven-dependency" && r.Reason == "external_artifact" {
			continue
		}
		out = append(out, r)
	}
	return out
}
func structuralRole(p string, roles []string) string {
	base := strings.ToLower(path.Base(p))
	for _, r := range roles {
		if r == "parent" || r == "bom-import" {
			return "parent_or_bom_changed"
		}
	}
	for _, r := range roles {
		if strings.Contains(r, "lock") {
			return "lockfile_changed"
		}
	}
	if base == "directory.packages.props" {
		return "central_management_changed"
	}
	if strings.Contains(base, "lock") || base == "go.sum" {
		return "lockfile_changed"
	}
	if base == "go.work" || base == "pnpm-workspace.yaml" || strings.HasPrefix(base, "settings.gradle") {
		return "workspace_membership_changed"
	}
	if base == "directory.build.props" || base == "directory.build.targets" || base == "global.json" || base == "gradle.properties" || strings.HasSuffix(base, ".gradle") || strings.HasSuffix(base, ".gradle.kts") || strings.Contains(base, "toolchain") || strings.HasPrefix(base, "rust-toolchain") || base == ".npmrc" || base == "nuget.config" {
		return "build_or_toolchain_config_changed"
	}
	return ""
}
