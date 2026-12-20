package mapdoc

import "testing"

func reconciliationValidationFixture() Document {
	d := Document{ResolutionUnits: &ResolutionReport{InventoryComplete: true, Units: []ResolutionUnit{{ID: "unit", Ecosystem: "maven", Members: []string{"pom.xml"}, Coverage: ResolutionCoverage{LocalMembership: "complete", LocalInputs: "complete"}}}}, Nodes: []Node{{ID: "component", Kind: NodeComponent, Paths: []string{"pom.xml"}}, {ID: "report", Kind: NodeToolRun, Properties: map[string]string{"report_kind": "syft-json", "binding": "verified", "package_scope": "all", "report_coverage": "complete", "covered_member_ids": `["pom.xml"]`}}}}
	d.DependencyReconciliation = &DependencyReconciliation{Version: "1", RuleSet: "maven-direct-package-comparison-v1", Coverage: Coverage{Status: CoverageComplete}, Comparisons: []DependencyComparison{{UnitID: "unit", Member: "pom.xml", ComponentID: "component", ReportID: "report", ReportKind: "syft-json", SourceBinding: "verified", ReportScope: "all", ReportCoverage: "complete", Declaration: DependencyDeclaration{Kind: "maven-dependency", Value: "example:lib:1", State: "declared", Evidence: []Evidence{{Basis: BasisDeclaredConfig, Path: "pom.xml", SourceKind: SourceConfiguration, Rule: &Producer{ID: "componentmap", Version: "1"}}}}, Identity: DependencyIdentity{Ecosystem: "maven", Namespace: "example", Name: "lib", Version: "1", Type: "jar", Scope: "compile", Optional: "false"}, State: "missing_from_report", ReasonCodes: []string{"comparable_direct_declaration_not_in_attested_member_report"}, PackageIDs: []string{}}}}
	return d
}
func TestValidateReconciliation(t *testing.T) {
	if err := validateDependencyReconciliation(reconciliationValidationFixture()); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Document){func(d *Document) { d.DependencyReconciliation.Version = "unknown" }, func(d *Document) { d.DependencyReconciliation.Comparisons[0].Member = "other/pom.xml" }, func(d *Document) { d.DependencyReconciliation.Comparisons[0].SourceBinding = "unknown" }, func(d *Document) { d.DependencyReconciliation.Comparisons[0].State = "pass" }, func(d *Document) { d.DependencyReconciliation.Comparisons[0].ReportID = "missing" }, func(d *Document) { d.Nodes[1].Properties["report_coverage"] = "partial" }, func(d *Document) { d.DependencyReconciliation.Comparisons[0].PackageIDs = []string{"missing-package"} }, func(d *Document) { d.DependencyReconciliation.Truncated = true }} {
		d := reconciliationValidationFixture()
		mutate(&d)
		if validateDependencyReconciliation(d) == nil {
			t.Fatal("invalid comparison accepted")
		}
	}
}
