package dircuemap

import (
	"slices"
	"strings"
	"testing"
)

func TestUnitRetentionUnderPressure(t *testing.T) {
	makeRow := func() UnitChange {
		return UnitChange{ID: "maven:pom.xml", Status: "changed", Inputs: []InputChange{{Path: "pom.xml"}, {Path: "settings.xml"}}, DependencyDelta: DependencyDelta{
			Coverage: "complete", Changed: []DeclarationChange{{BaseValue: DirectDeclaration{Version: "1"}, HeadValue: DirectDeclaration{Version: "2"}}},
		}}
	}
	row := makeRow()
	coverage := ComparisonCoverage{Coverage: "complete"}
	budget := diffBudget{2, 4096}
	if !retainUnit(&row, &budget, &coverage) || len(row.DependencyDelta.Changed) != 1 || row.OmittedInputs != 2 || len(row.Inputs) != 0 || coverage.Coverage != "partial" || budget.rows != 0 {
		t.Fatal(row, budget, coverage)
	}
	row = makeRow()
	row.DependencyDelta.Changed[0].BaseValue.Version = strings.Repeat("x", 1024)
	budget = diffBudget{8, 512}
	if !retainUnit(&row, &budget, &coverage) || row.DependencyDelta.Coverage != "partial" || len(row.DependencyDelta.StructuralChanges) != 1 || row.DependencyDelta.StructuralChanges[0].Code != "delta_limit_reached" || !slices.Contains(coverage.Reasons, "delta_limit_reached") {
		t.Fatal(row, budget, coverage)
	}
	if retainUnit(&row, &diffBudget{1, 100}, &coverage) {
		t.Fatal("accepted oversized unit")
	}
}
