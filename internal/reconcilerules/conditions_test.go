package reconcilerules

import (
	"testing"

	"github.com/war-and-code/dircue/v2/pkg/mapdoc"
)

func TestMavenConditionWork(t *testing.T) {
	// A module can be both an input to the aggregator and a consumer of
	// its profile. A local condition on that module must not stop traversal.
	u := &mapdoc.ResolutionUnit{
		Ecosystem: "maven",
		Conditions: []mapdoc.ResolutionCondition{
			{Path: "pom.xml", Code: "maven_activation_property"},
			{Path: "m/pom.xml", Code: "maven_version_range"},
		},
		Relationships: []mapdoc.ResolutionRelationship{
			{From: "pom.xml", To: "m/pom.xml", Kind: "module"},
			{From: "pom.xml", To: "m/pom.xml", Kind: "parent"},
			{From: "app/pom.xml", To: "m/pom.xml", Kind: "bom-import"},
		},
	}
	var index Index
	work := 100
	v, ok := index.versionConditions(u, &work)
	if !ok || v.reason("app/pom.xml", "g:lib") != "unevaluated_resolution_conditions" || v.reason("other/pom.xml", "g:lib") != "" {
		t.Fatalf("lost profile scope: %+v", v)
	}
	// Budget for indexing inputs alone must not cover propagation too.
	work = len(u.Conditions) + len(u.Relationships)
	if _, ok := index.versionConditions(u, &work); ok || work != 0 {
		t.Fatal("unbudgeted condition propagation")
	}

	u.Conditions = nil
	u.ReasonCodes = []string{"context_limit"}
	work = 100
	v, ok = index.versionConditions(u, &work)
	if !ok || v.reason("app/pom.xml", "g:lib") != "unevaluated_resolution_conditions" {
		t.Fatal("truncated conditions treated as complete")
	}
}
