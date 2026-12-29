package dircuemap

import (
	"strings"

	"github.com/war-and-code/dircue/v2/internal/packageevidence"
	"github.com/war-and-code/dircue/v2/internal/reconcilerules"
)

func (run *reconciliationRun) compare(a *analysis) {
	r := a.report
	byMember := map[string][]claim{}
	for _, c := range a.input.claims {
		byMember[c.member] = append(byMember[c.member], c)
	}
	for _, id := range run.units {
		for _, d := range run.declarations[id] {
			claims := byMember[d.Member]
			if len(claims) == 0 {
				claims = byMember[""]
			}
			// Each emitted comparison repeats its target context, even when
			// many bindings share a single declaration.
			cost := 1 + len(d.Frameworks) + len(d.Runtimes)
			found := false
			for _, c := range claims {
				if !run.step(r) {
					return
				}
				if c.unit != "" && c.unit != id || c.member == "" && c.target != "" {
					continue
				}
				if !run.charge(r, cost-1) {
					return
				}
				found = true
				run.compareOne(a, id, d, c)
			}
			if !found {
				if !run.charge(r, cost) {
					return
				}
				run.compareOne(a, id, d, claim{})
			}
		}
	}
}

func (run *reconciliationRun) compareOne(a *analysis, id string, d reconcilerules.Direct, c claim) {
	b := c.Assertion
	row := PackageComparison{
		UnitID: id, MemberID: d.Member, TargetID: c.target, BindingID: c.ID, Scope: b.Scope,
		Framework: b.Framework, Runtime: b.Runtime, RuleSet: d.RuleSet, Coordinate: d.Coordinate, Key: d.Key,
		DeclaredVersion: d.Version, VersionSource: d.VersionSource, DeclaredScope: d.Scope,
		ObservedFrameworks: d.Frameworks, ObservedRuntimes: d.Runtimes, Presence: "unknown",
		Attribution: "unattributed", DirectEdge: "unknown", Status: "indeterminate", Components: []int{},
	}
	row.Reason = run.evaluate(a, &row, d, c)
	if run.keep(a.report, row) {
		a.report.Comparisons = append(a.report.Comparisons, row)
	}
	k := observationKey{
		subject: subject{id, d.Member, c.target}, scope: b.Scope, framework: b.Framework, runtime: b.Runtime,
		context: b.ContextSHA256, rules: d.RuleSet, key: d.Key, version: d.Version, declaredScope: d.Scope,
	}
	state, ok := run.observations[k]
	if ok || len(run.observations) < 65536 {
		if !ok {
			state.status = row.Status
		}
		state.disagrees = state.disagrees || state.status != row.Status
		if row.ObservedVersion != "" {
			if state.version != "" && !d.SameObservedVersion(state.version, row.ObservedVersion) {
				state.disagrees = true
			}
			state.version = row.ObservedVersion
		}
		state.matched = state.matched || row.Status == "supported_match"
		run.observations[k] = state
	} else {
		run.result.limit("summary_limit_reached")
	}
	switch row.Status {
	case "missing_from_report":
		run.result.Summary.Missing++
	case "version_conflict":
		run.result.Summary.Conflicts++
	case "indeterminate":
		run.result.Summary.Indeterminate++
	}
}

// Presence is report-wide. Attribution and relationship evidence must
// independently identify the requested member and, if supplied, root.
func (run *reconciliationRun) evaluate(a *analysis, row *PackageComparison, d reconcilerules.Direct, c claim) string {
	r := a.report
	candidates := a.packages[packageKey{d.Ecosystem, d.Key}]
	requested := subject{row.UnitID, d.Member, c.target}
	// An occurrence can establish a root even without a caller-supplied
	// reference. Never combine that traversal with an explicit root.
	binding := ""
	if c.RootStatus == "matched" {
		binding = c.ID
	}
	b := c.Assertion
	allowMember := (c.target == "" || c.manifestTarget) && a.memberClaims[d.Member] <= 1 && b.RootRefSHA256 == ""
	scope := rootScope{requested, binding}
	if binding == "" && allowMember {
		// Inferred roots are indexed by observed member path, without a caller target ID.
		scope.target = ""
	}
	root, rooted := a.rootStates[scope]
	version := ""
	uncertain := false
	direct, transitive := false, false
	attributed := false
	for _, i := range candidates {
		if !run.step(r) {
			return "join_work_limit"
		}
		row.Presence = "present"
		row.Components = append(row.Components, i)
		pkg, l := a.input.bom.Components[i], a.links[i]
		if rooted && i == root.index {
			// A root cannot be its own dependency.
			uncertain = true
			continue
		}
		owned := false
		for _, o := range l.owners {
			if !run.step(r) {
				return "join_work_limit"
			}
			if !compatible(o, requested) || o.MemberID != d.Member {
				continue
			}
			// Bindings for sibling targets or configurations cannot share
			// ownership merely because they point at the same manifest.
			if o.BindingID != "" && o.BindingID != c.ID {
				continue
			}
			if o.BindingID == "" && (!allowMember || binding != "" && o.Basis == "graph") {
				continue
			}
			if o.Basis == "graph" {
				if o.Depth == 1 {
					direct = true
				} else {
					transitive = true
				}
			}
			owned = true
		}
		if !owned {
			continue
		}
		attributed = true
		if l.ambiguous || pkg.Conflict || pkg.Version == "" || version != "" && !d.SameObservedVersion(version, pkg.Version) {
			uncertain = true
		}
		if d.Ecosystem == "maven" && !defaultMavenArtifact(pkg.PURL) {
			uncertain = true
		}
		version = pkg.Version
	}
	if attributed {
		row.Attribution = "attributed"
	}
	if uncertain || root.ambiguous {
		row.Attribution = "ambiguous"
		return "package_attribution_or_identity_uncertain"
	}
	row.ObservedVersion = version
	if reason := d.Qualify(b.Scope, b.Framework, b.Runtime); reason != "" {
		return reason
	}
	switch {
	case direct:
		row.DirectEdge = "direct"
	case transitive:
		row.DirectEdge = "transitive_only"
	case len(candidates) > 0 && root.complete:
		row.DirectEdge = "unreachable"
	}
	if c.SourceStatus != "matched_assertion" {
		return "source_unverified_or_mismatched"
	}
	if c.member != d.Member {
		return "member_coverage_unverified"
	}
	if c.ContextStatus != "matched_assertion" && c.ContextStatus != "absent" {
		return "context_unverified_or_mismatched"
	}
	if c.RootStatus != "unspecified" && c.RootStatus != "matched" {
		return "root_binding_unresolved"
	}
	if r.InventoryCoverage != "complete" || r.OmittedTraversals > 0 {
		return "incomplete_report_evidence"
	}
	if len(candidates) == 0 {
		if b.Coverage != "complete" || run.incomplete[row.UnitID] {
			return "incomplete_member_coverage"
		}
		if r.OpaqueNodes+r.Ambiguous+r.ConflictingIdentities+r.UnresolvedRefs+r.OmittedEdges > 0 || r.GraphCoverage == "partial" {
			return "incomplete_package_evidence"
		}
		row.Presence = "absent"
		row.Status = "missing_from_report"
		return ""
	}
	if !attributed || r.HasDependenciesGraph && row.DirectEdge == "unknown" {
		return "package_attribution_or_identity_uncertain"
	}
	if row.DirectEdge == "transitive_only" || row.DirectEdge == "unreachable" {
		return "direct_relationship_not_observed"
	}
	switch d.CompareVersion(version) {
	case "equal":
		row.Status = "supported_match"
		return ""
	case "different":
		row.Status = "version_conflict"
		return "different_literal_version"
	default:
		return "version_comparison_unresolved"
	}
}

func defaultMavenArtifact(purl string) bool {
	_, q, qualified := strings.Cut(purl, "?")
	if !qualified {
		return true
	}
	typ, classifier, valid := packageevidence.MavenQualifiers(q)
	return valid && typ == "jar" && classifier == ""
}
