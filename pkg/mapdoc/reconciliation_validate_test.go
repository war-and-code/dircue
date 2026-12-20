package mapdoc

import (
	"strings"
	"testing"
)

func TestValidateReconciliation(t *testing.T) {
	for name, mutate := range map[string]func(*Document){
		"version":           func(d *Document) { d.DependencyReconciliation.Version = "unknown" },
		"member":            func(d *Document) { d.DependencyReconciliation.Comparisons[0].Member = "other/pom.xml" },
		"binding":           func(d *Document) { d.DependencyReconciliation.Comparisons[0].SourceBinding = "unknown" },
		"state":             func(d *Document) { d.DependencyReconciliation.Comparisons[0].State = "pass" },
		"report":            func(d *Document) { d.DependencyReconciliation.Comparisons[0].ReportID = "missing" },
		"coverage":          func(d *Document) { d.Nodes[2].Properties["report_coverage"] = "partial" },
		"package":           func(d *Document) { d.DependencyReconciliation.Comparisons[0].PackageIDs = []string{"missing-package"} },
		"truncation":        func(d *Document) { d.DependencyReconciliation.Truncated = true },
		"missing row":       func(d *Document) { d.DependencyReconciliation.Comparisons = d.DependencyReconciliation.Comparisons[:1] },
		"scope":             func(d *Document) { d.DependencyReconciliation.Comparisons[1].Identity.Scope = "provided" },
		"empty report hash": func(d *Document) { delete(d.Nodes[2].Properties, "report_sha256") },
	} {
		t.Run(name, func(t *testing.T) {
			d := comparisonFixture()
			d.Source = Source{Mode: "git", Tree: strings.Repeat("1", 40)}
			props := d.Nodes[2].Properties
			props["reported_tree"] = d.Source.Tree
			props["report_sha256"] = strings.Repeat("a", 64)
			props["source_binding_basis"] = "caller_supplied_report_sha256_and_tree"
			props["coverage_basis"] = "caller_asserted"
			d.DependencyReconciliation = reconcileDependencies(d)
			if err := validateDependencyReconciliation(d); err != nil {
				t.Fatal(err)
			}
			mutate(&d)
			if validateDependencyReconciliation(d) == nil {
				t.Fatal("invalid comparison accepted")
			}
		})
	}
}
