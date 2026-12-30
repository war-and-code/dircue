package dircuemap_test

import (
	"strings"
	"testing"
)

func TestSavedDependencyDeltaPresenceAndConditions(t *testing.T) {
	empty := saveFixture(t, nil, snapshotOptions())
	original := saveFixture(t, map[string]string{"pom.xml": fixturePOM}, snapshotOptions())
	comparison := compareSaved(t, original, empty)
	units := comparison.ResolutionUnits.Units
	if len(units) != 1 || units[0].Status != "removed" || units[0].DependencyDelta.Coverage != "complete" || len(units[0].DependencyDelta.Removed) != 1 {
		t.Fatalf("removed unit: %+v", units)
	}
	profile := strings.Replace(fixturePOM, "<dependencies>", "<profiles><profile><id>conditional</id><dependencies>", 1)
	profile = strings.Replace(profile, "</dependencies>", "</dependencies></profile></profiles>", 1)
	conditional := saveFixture(t, map[string]string{"pom.xml": profile}, snapshotOptions())
	units = compareSaved(t, empty, conditional).ResolutionUnits.Units
	if len(units) != 1 || len(units[0].DependencyDelta.Added) != 1 || units[0].DependencyDelta.Added[0].Condition != "condition-present; expression-withheld" {
		t.Fatalf("conditional unit: %+v", units)
	}
}
