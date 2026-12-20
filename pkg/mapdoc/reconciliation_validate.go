package mapdoc

import (
	"encoding/json"
	"fmt"
	"slices"
)

func validateDependencyReconciliation(d Document) error {
	r := d.DependencyReconciliation
	if r == nil {
		return nil
	}
	fail := func(s string) error { return fmt.Errorf("%w: dependency_reconciliation: %s", ErrInvalid, s) }
	if r.Version != "1" || r.RuleSet != "maven-direct-package-comparison-v1" {
		return fail("unsupported version or rule set")
	}
	if err := validateCoverage(r.Coverage); err != nil {
		return err
	}
	if len(r.Comparisons) > 20000 {
		return fail("comparison limit exceeded")
	}
	if r.Truncated && r.Coverage.Status != CoveragePartial {
		return fail("truncation requires partial coverage")
	}
	if d.ResolutionUnits == nil {
		return fail("requires resolution_units")
	}
	units := map[string]ResolutionUnit{}
	for _, u := range d.ResolutionUnits.Units {
		units[u.ID] = u
	}
	nodes := map[string]Node{}
	for _, n := range d.Nodes {
		nodes[n.ID] = n
	}
	linked := map[string]bool{}
	for _, e := range d.Edges {
		if e.Type == EdgeAnalyzedBy {
			linked[e.From+"\x00"+e.To] = true
		}
	}
	bytes := 0
	for _, c := range r.Comparisons {
		raw, _ := json.Marshal(c)
		bytes += len(raw)
		if bytes > 8<<20 {
			return fail("comparison byte limit exceeded")
		}
		u, ok := units[c.UnitID]
		if !ok || !slices.Contains(u.Members, c.Member) {
			return fail("comparison references unknown unit member")
		}
		n, ok := nodes[c.ComponentID]
		if !ok || n.Kind != NodeComponent || !slices.Contains(n.Paths, c.Member) {
			return fail("comparison references wrong member component")
		}
		tool, ok := nodes[c.ReportID]
		if !ok || tool.Kind != NodeToolRun {
			return fail("comparison references unknown report")
		}
		if c.ReportKind != "syft-json" && c.ReportKind != "cyclonedx-json" {
			return fail("unsupported report kind")
		}
		kind := tool.Properties["report_kind"]
		if kind == "" && tool.Properties["tool"] == "syft" {
			kind = "syft-json"
		}
		if kind != c.ReportKind {
			return fail("report kind differs from report evidence")
		}
		if !slices.Contains([]string{"verified", "unknown", "mismatch", "caller_asserted"}, c.SourceBinding) {
			return fail("invalid source binding")
		}
		binding := tool.Properties["binding"]
		if binding == "" {
			binding = "unknown"
		}
		if binding != c.SourceBinding {
			return fail("source binding differs from report evidence")
		}
		if !slices.Contains([]string{"supported_match", "missing_from_report", "scope_excluded", "indeterminate", "not_direct"}, c.State) || len(c.ReasonCodes) == 0 {
			return fail("comparison state and reasons required")
		}
		if c.Identity.Ecosystem != "maven" || u.Ecosystem != "maven" {
			return fail("unsupported comparison ecosystem")
		}
		if c.Declaration.Kind == "" || c.Declaration.State == "" {
			return fail("declaration kind and state required")
		}
		if err := validateEvidence(c.Declaration.Evidence, false, false); err != nil {
			return fail("invalid declaration evidence")
		}
		for _, id := range c.PackageIDs {
			p, ok := nodes[id]
			if !ok || p.Kind != NodePackage || !linked[id+"\x00"+c.ReportID] {
				return fail("package does not belong to report")
			}
		}
		determinate := c.State == "supported_match" || c.State == "missing_from_report" || c.State == "scope_excluded"
		if determinate && (c.SourceBinding != "verified" || c.Declaration.Kind != "maven-dependency" || c.Declaration.State != "declared" || c.Declaration.Condition != "" || u.Coverage.LocalMembership != "complete") {
			return fail("determinate comparison lacks verified direct declaration")
		}
		if c.State == "supported_match" && len(c.PackageIDs) != 1 {
			return fail("supported match requires exactly one package occurrence")
		}
		if c.State == "missing_from_report" {
			var members []string
			_ = json.Unmarshal([]byte(tool.Properties["covered_member_ids"]), &members)
			if len(c.PackageIDs) != 0 || c.ReportCoverage != "complete" || (c.ReportScope != "all" && c.ReportScope != "runtime") || tool.Properties["report_coverage"] != "complete" || tool.Properties["package_scope"] != c.ReportScope || !slices.Contains(members, c.Member) || !d.ResolutionUnits.InventoryComplete || u.Coverage.LocalInputs != "complete" {
				return fail("missing comparison requires complete attested member coverage")
			}
		}
		if c.State == "scope_excluded" && (c.ReportScope != "runtime" || tool.Properties["package_scope"] != "runtime" || !slices.Contains([]string{"test", "provided", "system"}, c.Identity.Scope)) {
			return fail("scope exclusion requires runtime report and excluded scope")
		}
		if c.State == "not_direct" && c.Declaration.Kind == "maven-dependency" {
			return fail("direct dependency cannot be not_direct")
		}
	}
	return nil
}
