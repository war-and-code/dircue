package mapdoc

import (
	"encoding/json"
	"net/url"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/war-and-code/dircue/internal/packageevidence"
)

const comparisonVersion = "1"
const comparisonRuleSet = "maven-direct-package-comparison-v1"
const maxComparisons = 20000
const maxComparisonBytes = 8 << 20
const maxComparisonWork = 400000

type report struct {
	node                  Node
	kind, scope, coverage string
	members               map[string]bool
	membersAsserted       bool
	incompleteIdentities  bool
}
type packageOccurrence struct {
	node     Node
	identity DependencyIdentity
	valid    bool
	owner    string
}

// WithDependencyReconciliation returns a normalized copy of a map with
// member-level comparisons derived from its declarations and attached package
// evidence. Without Maven units and a supported report, the section is absent.
// It does not open any paths or load reports.
func WithDependencyReconciliation(input Document) (Document, error) {
	d, err := Normalize(input)
	if err != nil {
		return Document{}, err
	}
	if d.DependencyReconciliation == nil {
		if err := validatePackageReports(d); err != nil {
			return Document{}, err
		}
		d.DependencyReconciliation = reconcileDependencies(d)
	}
	return d, nil
}

// Construction and strict reading use the same versioned rules. A comparison
// is a derived observation, never an independent source of package evidence.
func reconcileDependencies(d Document) *DependencyReconciliation {
	if d.ResolutionUnits == nil || !slices.ContainsFunc(d.ResolutionUnits.Units, func(u ResolutionUnit) bool { return u.Ecosystem == "maven" }) {
		return nil
	}
	reports := map[string]report{}
	components := map[string][]Node{}
	componentByID := map[string]Node{}
	for _, n := range d.Nodes {
		if n.Kind == NodeToolRun {
			kind := n.Properties["report_kind"]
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
		if n.Kind == NodeComponent {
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
	out := &DependencyReconciliation{Version: comparisonVersion, RuleSet: comparisonRuleSet, Coverage: Coverage{Status: CoverageComplete, Reasons: []string{}}, Comparisons: []DependencyComparison{}}
	if len(d.Nodes) > maxComparisonWork || len(d.Edges) > maxComparisonWork {
		out.Truncated = true
		out.Coverage = Coverage{Status: CoveragePartial, Reasons: []string{"comparison_limit"}}
		return out
	}
	analyzed := map[string][]string{}
	owners := map[string]map[string]bool{}
	for _, e := range d.Edges {
		if e.Type == EdgeAnalyzedBy {
			if _, ok := reports[e.To]; ok {
				analyzed[e.From] = append(analyzed[e.From], e.To)
			}
		}
		if e.Type == EdgePackagedIn && (e.Discriminator == "provider_location" || strings.HasPrefix(e.Discriminator, "declared_requirement:")) {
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
	index := map[string][]packageOccurrence{}
	for _, n := range d.Nodes {
		if n.Kind != NodePackage {
			continue
		}
		id, valid := packageIdentity(n)
		// A contradiction can affect a different coordinate than the one
		// encoded in the URL. No negative observation is safe in that report.
		if !valid && !otherEcosystem(n.Properties["purl"]) || slices.Contains(n.Coverage.Reasons, "conflicting_component_identity") {
			for _, rid := range analyzed[n.ID] {
				r := reports[rid]
				r.incompleteIdentities = true
				reports[rid] = r
			}
		}
		if id.Name == "" {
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
			index[rid+"\x00"+identityKey(id)] = append(index[rid+"\x00"+identityKey(id)], packageOccurrence{n, id, valid, owner})
		}
	}
	units := append([]ResolutionUnit{}, d.ResolutionUnits.Units...)
	sort.Slice(units, func(i, j int) bool { return units[i].ID < units[j].ID })
	rids := []string{}
	for id := range reports {
		rids = append(rids, id)
	}
	sort.Strings(rids)
	work, bytes := 0, 0
	stop := func() {
		out.Truncated = true
		out.Coverage = Coverage{Status: CoveragePartial, Reasons: []string{"comparison_limit"}}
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
				out.Coverage.Status = CoveragePartial
				out.Coverage.Reasons = append(out.Coverage.Reasons, "member_component_ambiguous_or_missing")
				continue
			}
			c := cs[0]
			if len(c.Facts) > maxComparisons {
				stop()
				return out
			}
			type keyedFact struct {
				fact Fact
				key  string
			}
			sortedFacts := []keyedFact{}
			for _, fact := range c.Facts {
				if len(fact.Value) > 16384 || len(fact.Condition) > 16384 || len(fact.Evidence) > 64 {
					stop()
					return out
				}
				if fact.Kind == "declared_requirement" && comparisonKind(fact.Name) {
					sortedFacts = append(sortedFacts, keyedFact{fact, factKey(fact)})
				}
			}
			sort.SliceStable(sortedFacts, func(i, j int) bool { return sortedFacts[i].key < sortedFacts[j].key })
			for _, kf := range sortedFacts {
				fact := kf.fact
				identity := declarationIdentity(fact)
				key := identityKey(identity)
				for _, rid := range rids {
					work++
					if work > maxComparisonWork || len(out.Comparisons) >= maxComparisons {
						stop()
						return out
					}
					r := reports[rid]
					row := compareDependency(u, member, c, fact, identity, r, index[rid+"\x00"+key], &work)
					if work > maxComparisonWork {
						stop()
						return out
					}
					if row.State == "missing_from_report" && !d.ResolutionUnits.InventoryComplete {
						row.State = "indeterminate"
						row.ReasonCodes = []string{"local_inventory_incomplete"}
					}
					b, _ := json.Marshal(row)
					if bytes+len(b) > maxComparisonBytes {
						stop()
						return out
					}
					bytes += len(b)
					out.Comparisons = append(out.Comparisons, row)
					if row.State == "indeterminate" {
						out.Coverage.Status = CoveragePartial
						out.Coverage.Reasons = append(out.Coverage.Reasons, "indeterminate_comparisons")
					}
				}
			}
		}
	}
	out.Coverage.Reasons = uniqueReasons(out.Coverage.Reasons)
	return out
}
func comparisonKind(k string) bool {
	switch k {
	case "maven-dependency", "maven-managed-dependency", "maven-bom-import", "maven-plugin", "maven-managed-plugin", "maven-parent":
		return true
	}
	return false
}
func factKey(f Fact) string { b, _ := json.Marshal(f); return string(b) }
func identityKey(i DependencyIdentity) string {
	return i.Ecosystem + ":" + i.Namespace + ":" + i.Name
}
func declarationIdentity(f Fact) DependencyIdentity {
	id := DependencyIdentity{Ecosystem: "maven", Type: "jar", Scope: "compile", Optional: "false"}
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
func exactMavenField(s string) bool {
	return s != "" && utf8.ValidString(s) && !strings.ContainsAny(s, "${}[](),*+ :/@?#%\\") && strings.IndexFunc(s, unicode.IsControl) < 0 && s != "LATEST" && s != "RELEASE"
}

// A package URL with an explicit, different ecosystem is irrelevant to a
// Maven comparison. Malformed or missing identities must remain uncertain.
func otherEcosystem(purl string) bool {
	body, ok := strings.CutPrefix(purl, "pkg:")
	typ, name, sep := strings.Cut(body, "/")
	return ok && sep && typ != "" && name != "" && typ != "maven" && strings.Trim(typ, "abcdefghijklmnopqrstuvwxyz0123456789.+-") == ""
}

func packageIdentity(n Node) (DependencyIdentity, bool) {
	id := DependencyIdentity{Ecosystem: "maven", Type: "jar"}
	s, ok := strings.CutPrefix(n.Properties["purl"], "pkg:maven/")
	if !ok || strings.Contains(s, "#") {
		return id, false
	}
	body, query, hasQuery := strings.Cut(s, "?")
	coords, version, hasVersion := strings.Cut(body, "@")
	group, artifact, sep := strings.Cut(coords, "/")
	if !sep || strings.Contains(artifact, "/") {
		return id, false
	}
	var err error
	if id.Namespace, err = url.PathUnescape(group); err != nil {
		return id, false
	}
	if id.Name, err = url.PathUnescape(artifact); err != nil {
		return id, false
	}
	if id.Version, err = url.PathUnescape(version); err != nil || !hasVersion {
		return id, false
	}
	if hasQuery {
		id.Type, id.Classifier, ok = packageevidence.MavenQualifiers(query)
		if !ok {
			return id, false
		}
	}
	v := n.Properties["version"]
	return id, exactMavenField(id.Version) && exactMavenField(id.Namespace) && exactMavenField(id.Name) && exactMavenField(id.Type) && (v == "" || v == id.Version)
}
func compareDependency(u ResolutionUnit, member string, c Node, f Fact, identity DependencyIdentity, r report, candidates []packageOccurrence, work *int) DependencyComparison {
	row := DependencyComparison{UnitID: u.ID, Member: member, ComponentID: c.ID, ReportID: r.node.ID, ReportKind: r.kind, SourceBinding: bindingOrUnknown(r.node.Properties["binding"]), ReportScope: r.scope, ReportCoverage: r.coverage, Declaration: DependencyDeclaration{Kind: f.Name, Value: f.Value, State: f.State, Condition: f.Condition, Evidence: append([]Evidence{}, f.Evidence...)}, Identity: identity, State: "indeterminate", ReasonCodes: []string{}, PackageIDs: []string{}}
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
	if f.State != "declared" || !exactMavenField(id.Namespace) || !exactMavenField(id.Name) || !exactMavenField(id.Version) {
		add("unresolved_declaration_identity")
	}
	if f.Coverage.Status != CoverageComplete {
		add("partial_declaration_coverage")
	}
	if row.SourceBinding != "verified" {
		add("source_binding_" + row.SourceBinding)
	}
	if u.Coverage.LocalMembership != "complete" {
		add("partial_unit_membership")
	}
	if id.Optional != "false" {
		add("optional_or_unresolved_dependency")
	}
	if _, present := f.Properties["maven_classifier"]; present && (!exactMavenField(id.Classifier) || len(id.Classifier) > 64) {
		add("unsupported_dependency_classifier")
	}
	if r.membersAsserted && !r.members[member] {
		add("member_report_coverage_not_attested")
	}
	if !exactMavenField(id.Type) || len(id.Type) > 64 {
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

	unattributed, conflicting := false, false
	for _, p := range candidates {
		*work++
		if *work > maxComparisonWork {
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
		row.PackageIDs = append(row.PackageIDs, p.node.ID)
		if !p.valid || p.identity.Version != id.Version || p.identity.Type != id.Type || p.identity.Classifier != id.Classifier {
			conflicting = true
		}
	}
	sort.Strings(row.PackageIDs)
	if id.Classifier != "" && len(row.PackageIDs) == 0 {
		add("classifier_coverage_unproven")
	}
	if blocked {
		return row
	}
	if len(row.PackageIDs) == 1 && !conflicting && !unattributed {
		row.State = "supported_match"
		add("member_ecosystem_namespace_name_version_type_match")
		if id.Classifier != "" {
			add("classifier_match")
		}
		return row
	}
	if len(row.PackageIDs) > 1 {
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
func dComplete(u ResolutionUnit) bool {
	return u.Coverage.LocalMembership == "complete" && u.Coverage.LocalInputs == "complete"
}
func bindingOrUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
func uniqueReasons(s []string) []string {
	slices.Sort(s)
	return slices.Compact(s)
}

func occurrenceUnder(n, c Node) bool {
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
func uncertainAttribution(n Node) bool {
	for _, reason := range n.Coverage.Reasons {
		switch reason {
		case "component_location_withheld_or_unconfined", "component_location_unavailable", "component_unassigned", "duplicate_component_reference", "conflicting_component_identity", "package_location_withheld_or_unconfined", "attachment_record_limit_reached":
			return true
		}
	}
	return false
}
