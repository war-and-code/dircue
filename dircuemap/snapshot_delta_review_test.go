package dircuemap_test

import (
	"strings"
	"testing"

	"github.com/war-and-code/dircue/v2/dircuemap"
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

func TestSnapshotCompareReconcileJoin(t *testing.T) {
	empty := saveFixture(t, nil, snapshotOptions())
	for _, tc := range []struct{ path, body, key, coordinate, version, declared string }{
		{"pom.xml", fixturePOM, "org.example:lib:jar", "org.example:lib", "1", "1"},
		{"requirements.txt", "Flask == 3.0.0\n", "flask", "Flask", "==3.0.0", "3.0.0"},
		{"Cargo.toml", "[package]\nname='example'\nversion='1.0.0'\n[dependencies]\nmy_lib='= 1.0.0'\n", "my-lib", "my_lib", "=1.0.0", "1.0.0"},
		{"App.csproj", `<Project><ItemGroup><PackageReference Include="Foo.Bar" Version="1.0.0"/></ItemGroup></Project>`, "foo.bar", "Foo.Bar", "1.0.0", "1.0.0"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			head := saveFixture(t, map[string]string{tc.path: tc.body}, snapshotOptions())
			units := compareSaved(t, empty, head).ResolutionUnits.Units
			if len(units) != 1 || len(units[0].DependencyDelta.Added) != 1 {
				t.Fatalf("units: %+v", units)
			}
			delta := units[0].DependencyDelta.Added[0]
			report := cyclone("", "")
			rows := reconcile(t, head, []dircuemap.ReportAttachment{report}, dircuemap.ReconcileOptions{Bindings: []dircuemap.ReportBinding{bind(head, report, tc.path)}}).Reports[0].Comparisons
			key := delta.Key
			if delta.Ecosystem == "maven" {
				key = delta.Coordinate
			}
			if delta.Key != tc.key || delta.Coordinate != tc.coordinate || delta.Version != tc.version || len(rows) != 1 || rows[0].UnitID != units[0].ID || rows[0].MemberID != delta.Manifest || rows[0].Key != key || rows[0].DeclaredVersion != tc.declared {
				t.Fatalf("delta %+v, rows %+v", delta, rows)
			}
		})
	}
}
