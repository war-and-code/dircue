package dircuemap

import (
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestScopeAssociationChangesOnPartialUnits(t *testing.T) {
	makeUnit := func() mapdoc.ResolutionUnit {
		return mapdoc.ResolutionUnit{
			ID: "same", Fingerprint: mapdoc.ResolutionFingerprint{Status: "partial"},
			Inputs:             []mapdoc.ResolutionInput{{Path: "manifest", Status: "complete", SHA256: "before"}},
			ExternalReferences: []mapdoc.ResolutionExternalReference{{Value: "before"}},
			PackageSources:     []mapdoc.PackageSource{{Origin: "before"}},
			MavenManagement:    &mapdoc.MavenManagementObservation{Declarations: []mapdoc.MavenManagementDeclaration{{Candidates: []mapdoc.MavenManagementCandidate{{Version: "before"}}}}},
			NuGetLinks:         &mapdoc.NuGetLinks{Links: []mapdoc.NuGetLink{{Resolved: "before"}}},
			GradleDependencies: []mapdoc.GradleDependency{{Value: "before"}},
			NamespaceEvidence:  &mapdoc.NamespaceEvidence{Matches: []mapdoc.NamespaceMatch{{Coordinate: "before"}}},
		}
	}
	for field, mutate := range map[string]func(*mapdoc.ResolutionUnit){
		"unchanged":    nil,
		"adapter":      func(u *mapdoc.ResolutionUnit) { u.AdapterVersion = "after" },
		"root":         func(u *mapdoc.ResolutionUnit) { u.Root = "after" },
		"ecosystem":    func(u *mapdoc.ResolutionUnit) { u.Ecosystem = "after" },
		"input digest": func(u *mapdoc.ResolutionUnit) { u.Inputs[0].SHA256 = "after" },
		"external":     func(u *mapdoc.ResolutionUnit) { u.ExternalReferences[0].Value = "after" },
		"origin":       func(u *mapdoc.ResolutionUnit) { u.PackageSources[0].Origin = "after" },
		"maven":        func(u *mapdoc.ResolutionUnit) { u.MavenManagement.Declarations[0].Candidates[0].Version = "after" },
		"nuget":        func(u *mapdoc.ResolutionUnit) { u.NuGetLinks.Links[0].Resolved = "after" },
		"gradle":       func(u *mapdoc.ResolutionUnit) { u.GradleDependencies[0].Value = "after" },
		"namespace":    func(u *mapdoc.ResolutionUnit) { u.NamespaceEvidence.Matches[0].Coordinate = "after" },
	} {
		before, after := []mapdoc.ResolutionUnit{makeUnit()}, []mapdoc.ResolutionUnit{makeUnit()}
		if mutate != nil {
			mutate(&after[0])
		}
		affected := map[string]bool{}
		markAssociationChanges(before, after, affected)
		if affected["same"] != (mutate != nil) {
			t.Errorf("%s: affected=%v", field, affected)
		}
	}
}

func TestScopeCompositeCyclesAndCatalogRoots(t *testing.T) {
	units := []mapdoc.ResolutionUnit{
		{ID: "root", Ecosystem: "gradle", Root: ".", Relationships: []mapdoc.ResolutionRelationship{{Kind: "gradle-composite", To: "logic/gradle/libs.versions.toml"}}},
		{ID: "logic", Ecosystem: "gradle", Root: "logic", Relationships: []mapdoc.ResolutionRelationship{{Kind: "gradle-composite", To: "gradle/libs.versions.toml"}}},
		{ID: "unrelated", Ecosystem: "maven", Root: "logic"},
	}
	for _, name := range []string{"logic/src/main/java/Convention.java", "src/main/kotlin/Plugin.kt"} {
		affected := map[string]bool{}
		markGradleCompositeChanges(units, []string{name}, affected)
		if len(affected) != 2 || !affected["root"] || !affected["logic"] {
			t.Errorf("%s: affected=%v", name, affected)
		}
	}
}
