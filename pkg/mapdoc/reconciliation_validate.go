package mapdoc

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
)

func validateDependencyReconciliation(d Document) error {
	r := d.DependencyReconciliation
	if r == nil {
		return nil
	}
	if r.Version != comparisonVersion || r.RuleSet != comparisonRuleSet || len(r.Comparisons) > maxComparisons {
		return fmt.Errorf("%w: unsupported dependency reconciliation or comparison limit exceeded", ErrInvalid)
	}
	if err := validatePackageReports(d); err != nil {
		return err
	}
	if !reflect.DeepEqual(r, reconcileDependencies(d)) {
		return fmt.Errorf("%w: dependency reconciliation differs from retained evidence", ErrInvalid)
	}
	return nil
}

// The saved document can verify internal consistency, never the provenance
// of a caller's assertion about an external report.
func validatePackageReports(d Document) error {
	for _, n := range d.Nodes {
		p := n.Properties
		if n.Kind != NodeToolRun || p["report_kind"] != "syft-json" && p["report_kind"] != "cyclonedx-json" {
			continue
		}
		fail := func(field string) error { return fmt.Errorf("%w: inconsistent package report %s", ErrInvalid, field) }
		if !slices.Contains([]string{"unknown", "caller_asserted", "mismatch", "verified"}, p["binding"]) {
			return fail("binding")
		}
		var digest [sha256.Size]byte
		tree := p["reported_tree"]
		if tree != "" && (!fullObjectID.MatchString(tree) || !decodeResolutionHex(p["report_sha256"], &digest) || p["source_binding_basis"] != "caller_supplied_report_sha256_and_tree") {
			return fail("identity")
		}
		if p["binding"] == "verified" && (d.Source.Mode != "git" || tree == "" || tree != d.Source.Tree) {
			return fail("source tree")
		}
		if p["binding"] == "mismatch" && (d.Source.Mode != "git" || tree == "" || tree == d.Source.Tree) {
			return fail("source mismatch")
		}
		if p["package_scope"] == "unknown" && p["report_coverage"] == "partial" && p["covered_member_ids"] == "" {
			continue
		}
		if tree == "" || p["coverage_basis"] != "caller_asserted" || !slices.Contains([]string{"all", "runtime"}, p["package_scope"]) || !slices.Contains([]string{"complete", "partial"}, p["report_coverage"]) {
			return fail("coverage")
		}
		var members []string
		if json.Unmarshal([]byte(p["covered_member_ids"]), &members) != nil || len(members) == 0 || len(members) > 1024 {
			return fail("members")
		}
		seen := make(map[string]bool, len(members))
		for _, member := range members {
			if !resolutionFilePath(member) || len(member) > 1024 || seen[member] {
				return fail("member")
			}
			seen[member] = true
		}
	}
	return nil
}
