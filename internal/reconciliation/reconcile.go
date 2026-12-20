// Package reconciliation compares source declarations with explicitly attached
// package observations. It never reads files, resolves dependencies or runs tools.
package reconciliation

import (
	"encoding/json"
	"net/url"
	"path"
	"sort"
	"strings"

	"github.com/war-and-code/dircue/pkg/mapdoc"
)

const Version = "1"
const RuleSet = "maven-direct-package-comparison-v1"
const MaxComparisons = 20000
const MaxOutputBytes = 8 << 20
const maxWork = 400000

type report struct {
	node                  mapdoc.Node
	kind, scope, coverage string
	members               map[string]bool
	membersAsserted       bool
	incompleteIdentities  bool
}
type occurrence struct {
	node     mapdoc.Node
	identity mapdoc.DependencyIdentity
	valid    bool
	owner    string
}

// Build is optional: maps without Maven resolution units or attached supported
// package reports retain their previous document shape. No repository-wide
// package lookup is permitted to establish presence for a member.
func Build(d mapdoc.Document) *mapdoc.DependencyReconciliation {
	if d.ResolutionUnits == nil || len(d.ResolutionUnits.Units) == 0 {
		return nil
	}
	reports := map[string]report{}
	components := map[string][]mapdoc.Node{}
	componentByID := map[string]mapdoc.Node{}
	for _, n := range d.Nodes {
		if n.Kind == mapdoc.NodeToolRun {
			kind := n.Properties["report_kind"]
			if kind == "" && n.Properties["tool"] == "syft" {
				kind = "syft-json"
			}
			if kind == "syft-json" || kind == "cyclonedx-json" {
				r := report{node: n, kind: kind, scope: n.Properties["package_scope"], coverage: n.Properties["report_coverage"], members: map[string]bool{}}
				if r.scope == "" {
					r.scope = "unknown"
				}
				if r.coverage == "" {
					r.coverage = "unknown"
				}
				var ms []string
				_, r.membersAsserted = n.Properties["covered_member_ids"]
				if json.Unmarshal([]byte(n.Properties["covered_member_ids"]), &ms) == nil {
					for _, m := range ms {
						r.members[m] = true
					}
				}
				reports[n.ID] = r
			}
		}
		if n.Kind == mapdoc.NodeComponent {
			componentByID[n.ID] = n
			for _, p := range n.Paths {
				if path.Base(p) == "pom.xml" {
					components[p] = append(components[p], n)
				}
			}
		}
	}
	if len(reports) == 0 {
		return nil
	}
	out := &mapdoc.DependencyReconciliation{Version: Version, RuleSet: RuleSet, Coverage: mapdoc.Coverage{Status: mapdoc.CoverageComplete, Reasons: []string{}}, Comparisons: []mapdoc.DependencyComparison{}}
	if len(d.Nodes) > maxWork || len(d.Edges) > maxWork {
		out.Truncated = true
		out.Coverage = mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: []string{"comparison_limit"}}
		return out
	}
	analyzed := map[string][]string{}
	owners := map[string]map[string]bool{}
	for _, e := range d.Edges {
		if e.Type == mapdoc.EdgeAnalyzedBy {
			if _, ok := reports[e.To]; ok {
				analyzed[e.From] = append(analyzed[e.From], e.To)
			}
		}
		if e.Type == mapdoc.EdgePackagedIn && (e.Discriminator == "provider_location" || strings.HasPrefix(e.Discriminator, "declared_requirement:")) {
			if _, ok := componentByID[e.To]; ok {
				if owners[e.From] == nil {
					owners[e.From] = map[string]bool{}
				}
				owners[e.From][e.To] = true
			}
		}
	}
	// Index by report and Maven group/artifact, keeping version conflicts and
	// unattributed occurrences visible instead of flattening them into one set.
	index := map[string][]occurrence{}
	for _, n := range d.Nodes {
		if n.Kind != mapdoc.NodePackage {
			continue
		}
		id, valid := packageIdentity(n)
		if id.Name == "" {
			if n.Properties["purl"] == "" || strings.HasPrefix(n.Properties["purl"], "pkg:maven/") {
				for _, rid := range analyzed[n.ID] {
					r := reports[rid]
					r.incompleteIdentities = true
					reports[rid] = r
				}
			}
			continue
		}
		owner := ""
		if len(owners[n.ID]) == 1 && !uncertainAttribution(n) {
			for o := range owners[n.ID] {
				if occurrenceUnder(n, componentByID[o]) {
					owner = o
				}
			}
		}
		for _, rid := range analyzed[n.ID] {
			index[rid+"\x00"+identityKey(id)] = append(index[rid+"\x00"+identityKey(id)], occurrence{n, id, valid, owner})
		}
	}
	units := append([]mapdoc.ResolutionUnit{}, d.ResolutionUnits.Units...)
	sort.Slice(units, func(i, j int) bool { return units[i].ID < units[j].ID })
	rids := []string{}
	for id := range reports {
		rids = append(rids, id)
	}
	sort.Strings(rids)
	work, bytes := 0, 0
	stop := func() {
		out.Truncated = true
		out.Coverage = mapdoc.Coverage{Status: mapdoc.CoveragePartial, Reasons: []string{"comparison_limit"}}
	}
	for _, u := range units {
		if u.Ecosystem != "maven" {
			continue
		}
		members := append([]string{}, u.Members...)
		sort.Strings(members)
		for _, member := range members {
			cs := components[member]
			if len(cs) != 1 {
				out.Coverage.Status = mapdoc.CoveragePartial
				out.Coverage.Reasons = append(out.Coverage.Reasons, "member_component_ambiguous_or_missing")
				continue
			}
			c := cs[0]
			if len(c.Facts) > MaxComparisons {
				stop()
				return out
			}
			type keyedFact struct {
				fact mapdoc.Fact
				key  string
			}
			sortedFacts := []keyedFact{}
			for _, fact := range c.Facts {
				if len(fact.Value) > 16384 || len(fact.Condition) > 16384 || len(fact.Evidence) > 64 {
					stop()
					return out
				}
				if fact.Kind == "declared_requirement" && relevant(fact.Name) {
					sortedFacts = append(sortedFacts, keyedFact{fact, factKey(fact)})
				}
			}
			sort.SliceStable(sortedFacts, func(i, j int) bool { return sortedFacts[i].key < sortedFacts[j].key })
			facts := []mapdoc.Fact{}
			for _, kf := range sortedFacts {
				facts = append(facts, kf.fact)
			}
			for _, fact := range facts {
				if fact.Kind != "declared_requirement" || !relevant(fact.Name) {
					continue
				}
				for _, rid := range rids {
					work++
					if work > maxWork || len(out.Comparisons) >= MaxComparisons {
						stop()
						return out
					}
					r := reports[rid]
					row := compare(u, member, c, fact, r, index[rid+"\x00"+identityKey(declarationIdentity(fact))], &work)
					if work > maxWork {
						stop()
						return out
					}
					if row.State == "missing_from_report" && !d.ResolutionUnits.InventoryComplete {
						row.State = "indeterminate"
						row.ReasonCodes = append(row.ReasonCodes, "local_inventory_incomplete")
					}
					b, _ := json.Marshal(row)
					if bytes+len(b) > MaxOutputBytes {
						stop()
						return out
					}
					bytes += len(b)
					out.Comparisons = append(out.Comparisons, row)
					if row.State == "indeterminate" {
						out.Coverage.Status = mapdoc.CoveragePartial
						out.Coverage.Reasons = append(out.Coverage.Reasons, "indeterminate_comparisons")
					}
				}
			}
		}
	}
	out.Coverage.Reasons = unique(out.Coverage.Reasons)
	return out
}
func relevant(k string) bool {
	switch k {
	case "maven-dependency", "maven-managed-dependency", "maven-bom-import", "maven-plugin", "maven-managed-plugin", "maven-parent":
		return true
	}
	return false
}
func factKey(f mapdoc.Fact) string { b, _ := json.Marshal(f); return string(b) }
func identityKey(i mapdoc.DependencyIdentity) string {
	return i.Ecosystem + ":" + i.Namespace + ":" + i.Name
}
func declarationIdentity(f mapdoc.Fact) mapdoc.DependencyIdentity {
	id := mapdoc.DependencyIdentity{Ecosystem: "maven", Type: "jar", Scope: "compile", Optional: "false"}
	p := strings.Split(f.Value, ":")
	if len(p) == 2 || len(p) == 3 {
		id.Namespace, id.Name = p[0], p[1]
		if len(p) == 3 {
			id.Version = p[2]
		}
	}
	for key, dest := range map[string]*string{"maven_type": &id.Type, "maven_scope": &id.Scope, "maven_optional": &id.Optional, "maven_classifier": &id.Classifier} {
		if v, ok := f.Properties[key]; ok {
			*dest = v
		}
	}
	return id
}
func exact(s string) bool {
	return s != "" && !strings.ContainsAny(s, "${}[](),*+ \t\r\n") && s != "LATEST" && s != "RELEASE"
}
func packageIdentity(n mapdoc.Node) (mapdoc.DependencyIdentity, bool) {
	id := mapdoc.DependencyIdentity{Ecosystem: "maven", Type: "jar"}
	s := n.Properties["purl"]
	if !strings.HasPrefix(s, "pkg:maven/") {
		return id, false
	}
	s = strings.TrimPrefix(s, "pkg:maven/")
	if strings.Contains(s, "#") {
		return id, false
	}
	parts := strings.SplitN(s, "?", 2)
	body := parts[0]
	at := strings.LastIndex(body, "@")
	if at < 0 {
		return id, false
	}
	id.Version, _ = url.PathUnescape(body[at+1:])
	coords := strings.Split(body[:at], "/")
	if len(coords) != 2 {
		return id, false
	}
	id.Namespace, _ = url.PathUnescape(coords[0])
	id.Name, _ = url.PathUnescape(coords[1])
	valid := exact(id.Version) && exact(id.Namespace) && exact(id.Name)
	if len(parts) == 2 {
		q, err := url.ParseQuery(parts[1])
		if err != nil {
			valid = false
		}
		for key, vs := range q {
			if len(vs) != 1 {
				valid = false
			}
			if key == "type" {
				id.Type = vs[0]
			} else {
				valid = false
			}
		}
	}
	if v := n.Properties["version"]; v != "" && v != id.Version {
		valid = false
	}
	return id, valid
}
func compare(u mapdoc.ResolutionUnit, member string, c mapdoc.Node, f mapdoc.Fact, r report, candidates []occurrence, work *int) mapdoc.DependencyComparison {
	row := mapdoc.DependencyComparison{UnitID: u.ID, Member: member, ComponentID: c.ID, ReportID: r.node.ID, ReportKind: r.kind, SourceBinding: fallback(r.node.Properties["binding"]), ReportScope: r.scope, ReportCoverage: r.coverage, Declaration: mapdoc.DependencyDeclaration{Kind: f.Name, Value: f.Value, State: f.State, Condition: f.Condition, Evidence: append([]mapdoc.Evidence{}, f.Evidence...)}, Identity: declarationIdentity(f), State: "indeterminate", ReasonCodes: []string{}, PackageIDs: []string{}}
	add := func(s string) { row.ReasonCodes = append(row.ReasonCodes, s) }
	if f.Name != "maven-dependency" {
		row.State = "not_direct"
		add("managed_import_parent_or_plugin_declaration")
		return row
	}
	id := row.Identity
	if f.Condition != "" || f.State == "conditional" {
		add("conditional_declaration")
	}
	if f.State == "unresolved" || !exact(id.Namespace) || !exact(id.Name) || !exact(id.Version) {
		add("unresolved_declaration_identity")
	}
	if f.Coverage.Status != mapdoc.CoverageComplete {
		add("partial_declaration_coverage")
	}
	if row.SourceBinding != "verified" {
		add("source_binding_" + fallback(row.SourceBinding))
	}
	if u.Coverage.LocalMembership != "complete" {
		add("partial_unit_membership")
	}
	if id.Optional != "false" {
		add("optional_or_unresolved_dependency")
	}
	if _, present := f.Properties["maven_classifier"]; present {
		add("unsupported_dependency_classifier")
	}
	if r.membersAsserted && !r.members[member] {
		add("member_report_coverage_not_attested")
	}
	if id.Type == "" || !exact(id.Type) {
		add("unresolved_dependency_type")
	}
	validScope := id.Scope == "compile" || id.Scope == "runtime" || id.Scope == "test" || id.Scope == "provided" || id.Scope == "system"
	if !validScope {
		add("unresolved_dependency_scope")
	}
	blocked := len(row.ReasonCodes) > 0
	if !blocked && r.scope == "runtime" && (id.Scope == "test" || id.Scope == "provided" || id.Scope == "system") {
		row.State = "scope_excluded"
		add("runtime_report_excludes_declared_scope")
		return row
	}
	eligible := []occurrence{}
	unattributed, conflicting := false, false
	for _, p := range candidates {
		*work++
		if *work > maxWork {
			add("comparison_limit")
			return row
		}
		if p.owner == "" {
			unattributed = true
			continue
		}
		if p.owner != c.ID {
			continue
		}
		eligible = append(eligible, p)
		if !p.valid || p.identity.Version != id.Version || p.identity.Type != id.Type {
			conflicting = true
		}
	}
	for _, p := range eligible {
		row.PackageIDs = append(row.PackageIDs, p.node.ID)
	}
	sort.Strings(row.PackageIDs)
	if blocked {
		return row
	}
	if len(eligible) == 1 && !conflicting {
		row.State = "supported_match"
		add("member_ecosystem_namespace_name_version_type_match")
		return row
	}
	if len(eligible) > 1 {
		add("duplicate_member_package_identity")
		return row
	}
	if conflicting {
		add("version_or_qualifier_conflict")
		return row
	}
	if unattributed {
		add("package_attribution_unknown_or_ambiguous")
		return row
	}
	if r.incompleteIdentities {
		add("report_contains_uncomparable_package_identities")
	}
	if r.scope != "runtime" && r.scope != "all" {
		add("report_scope_unknown")
	}
	if r.coverage != "complete" {
		add("report_coverage_not_complete")
	}
	if !r.members[member] {
		add("member_report_coverage_not_attested")
	}
	if !dComplete(u) {
		add("local_inventory_incomplete")
	}
	if len(row.ReasonCodes) == 0 {
		row.State = "missing_from_report"
		add("comparable_direct_declaration_not_in_attested_member_report")
	}
	return row
}
func dComplete(u mapdoc.ResolutionUnit) bool {
	return u.Coverage.LocalMembership == "complete" && u.Coverage.LocalInputs == "complete"
}
func fallback(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
func unique(s []string) []string {
	sort.Strings(s)
	out := []string{}
	for _, v := range s {
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	return out
}

func occurrenceUnder(n, c mapdoc.Node) bool {
	root := c.Properties["root"]
	if root == "" {
		return false
	}
	found := false
	for _, p := range n.Paths {
		if p == "." {
			continue
		}
		found = true
		if path.IsAbs(p) || path.Clean(p) != p || strings.HasPrefix(p, "../") {
			return false
		}
		if root != "." && p != root && !strings.HasPrefix(p, root+"/") {
			return false
		}
	}
	return found
}

// Some providers retain a usable location alongside a withheld or conflicting
// one. The remaining path alone cannot establish exclusive member ownership.
func uncertainAttribution(n mapdoc.Node) bool {
	for _, reason := range n.Coverage.Reasons {
		switch reason {
		case "component_location_withheld_or_unconfined", "component_location_unavailable", "component_unassigned", "duplicate_component_reference", "conflicting_component_identity", "package_location_withheld_or_unconfined", "attachment_record_limit_reached":
			return true
		}
	}
	return false
}
