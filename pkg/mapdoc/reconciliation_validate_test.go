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

func TestUnassertedSyftCoverage(t *testing.T) {
	for _, scope := range []string{"", "unknown"} {
		for _, coverage := range []string{"", "unknown", "partial"} {
			d := comparisonFixture()
			p := map[string]string{"tool": "syft", "report_kind": "syft-json", "binding": "unknown", "package_scope": scope, "report_coverage": coverage}
			d.Nodes[2].Properties = p
			if err := validatePackageReports(d); err != nil {
				t.Fatal(err)
			}
			for _, row := range reconcileDependencies(d).Comparisons {
				if row.State != "indeterminate" {
					t.Fatal(row)
				}
			}
			for k, v := range map[string]string{"coverage_basis": "caller_asserted", "covered_member_ids": "[]", "report_coverage": "complete", "package_scope": "all"} {
				old := p[k]
				p[k] = v
				if validatePackageReports(d) == nil {
					t.Errorf("accepted %s=%s", k, v)
				}
				p[k] = old
			}
		}
	}
}

func TestLegacySyftToolWithoutReportKind(t *testing.T) {
	d := New()
	d.Coverage = []QuestionCoverage{{Question: QuestionSourceBinding, Scope: ".", Coverage: Coverage{Status: CoverageUnknown, Reasons: []string{"report_has_no_snapshot_identity"}}}}
	n := NewNode(NodeToolRun, []string{"."}, "syft:attachment:0")
	n.Coverage = Coverage{Status: CoverageUnknown, Reasons: []string{"report_has_no_snapshot_identity"}}
	n.Evidence = []Evidence{{Path: ".", Basis: BasisProviderReported, SourceKind: SourceFile, Provider: &Producer{ID: "syft", Version: "1"}}}
	n.Properties = map[string]string{"tool": "syft", "report_identity": "attachment:0", "binding": "unknown"}
	d.Nodes = []Node{n}
	ledger := []CoverageLedgerEntry{{Tool: "syft", ReportKind: "syft-json", Scope: ".", Ran: true, Binding: "unknown", State: "unknown"}}
	d.CoverageLedger = ledger
	if _, err := WithDependencyReconciliation(d); err != nil {
		t.Fatal(err)
	}
	d = comparisonFixture()
	d.Nodes[2] = n
	d.CoverageLedger = ledger
	got := reconcileDependencies(d)
	if got == nil || len(got.Comparisons) != 2 {
		t.Fatal(got)
	}
	for _, row := range got.Comparisons {
		if row.ReportKind != "syft-json" || row.ReportScope != "unknown" || row.ReportCoverage != "unknown" || row.State != "indeterminate" {
			t.Fatal(row)
		}
	}
}
